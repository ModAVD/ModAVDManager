// Package prefetch handles host data-disk sequential prefetch and guest launch-prefetch daemon setup.
package prefetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/guest"
	"modavd/internal/guestctl"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// The launch prefetch (guest.LaunchPrefetch, ModAVD/ModAVD#509). The first start of a game after a cold boot took
// about 3.7 s longer than a second start in the same boot (Arknights, 12-11), about 2.2 s of it before the title
// page, and read 200-300 MB more from the disk. After boot, the guest daemon prefetches the app requested by
// start --launch, or the game played last if none was requested. It reads the ranges recorded with mincore into
// the page cache at nice 10 in the background, subject to the guest's memory budget. The script's header has the details.
//
// The guest program (guest.PrefetchTool) is not in modavd: the package carries it next to the execution bridge, built
// from ModAVD's prefetch/ with the NDK. A package without it (an older SDK) only gets an info line.
//
// On by default. Windows and x86_64 guests only, like the tool.

// MODAVD_LAUNCH_PREFETCH=0, or launch_prefetch = false in the instance's modavd.toml (instsettings), stops the daemon
// and a replay or record in flight and starts none; the manifests stay in the guest.

// launchPrefetchTimeout: daemon starts the replay and the watcher in the background and waits up to a second for the
// watcher.
const launchPrefetchTimeout = 20 * time.Second

// guestPrefetchTool is where the tool goes in the guest (the script's default BIN).
var guestPrefetchTool = guest.Remote(guest.PrefetchTool)

// systemMemory queries host physical memory; tests replace it.
var systemMemory = host.GetSystemMemory

// Service coordinates host data prefetch and guest launch prefetch for one root.
type Service struct {
	Log              *logx.Logger
	SkipDiskStep     func(inst *avd.Instance, op func(engine.DiskOps) bool, what string) bool
	BridgePayloadDir func() string
	PushGuestScript  func(ctx context.Context, i int, name string) (string, bool)
	Push             func(ctx context.Context, i int, local, remote string) bool
	Shell            func(ctx context.Context, i int, command string, timeout time.Duration) adb.Result
	SystemMemory     func() (host.SystemMemory, error)
}

func (s *Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

func (s *Service) skipDiskStep(inst *avd.Instance, op func(engine.DiskOps) bool, what string) bool {
	if s.SkipDiskStep != nil {
		return s.SkipDiskStep(inst, op, what)
	}
	spec, ok := engine.For(inst.Engine)
	return !ok || !op(spec.Disk)
}

func (s *Service) sysMemory() (host.SystemMemory, error) {
	if s.SystemMemory != nil {
		return s.SystemMemory()
	}
	return systemMemory()
}

// prefetchToolPath is the tool in the SDK the instance runs on.
func (s *Service) prefetchToolPath() string {
	return filepath.Join(s.BridgePayloadDir(), guest.PrefetchTool)
}

// prefetchDaemonCommand takes only a package, never the activity. Check again at the guest shell boundary.
func prefetchDaemonCommand(remote, pkg string) string {
	cmd := "su 0 sh " + remote + " daemon"
	if validAppPackage(pkg) {
		cmd += " " + pkg
	}
	return cmd
}

// SetupLaunchPrefetch pushes the tool when the guest's copy differs from the package's, then starts the daemon (once
// per boot it replays; an adopted instance keeps its watcher). settings: off by launch_prefetch.
func (s *Service) SetupLaunchPrefetch(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, pkg string) {
	if s.skipDiskStep(inst, func(d engine.DiskOps) bool { return d.Prefetch }, "启动预读") {
		return
	}
	if !root.CurrentPlatform().Windows() || !bridgeGuestSupported(inst.Config) {
		return
	}
	i := inst.Index
	remote, ok := s.PushGuestScript(ctx, i, guest.LaunchPrefetch)
	if !ok {
		return
	}
	if !settings.LaunchPrefetch {
		s.Shell(ctx, i, "su 0 sh "+remote+" off", launchPrefetchTimeout)
		s.ReportLaunchPrefetch(i, settings, "", "")
		return
	}
	local := s.prefetchToolPath()
	b, err := os.ReadFile(local)
	if errors.Is(err, os.ErrNotExist) {
		s.log().Infof("实例 %d 启动预读: 这个包里没有客体程序 %s，跳过", i, local)
		return
	}
	if err == nil {
		err = prefetchToolCheck(b)
	}
	if err != nil {
		s.log().Warnf("实例 %d 启动预读: 包里的客体程序不能用（%v），跳过", i, err)
		return
	}
	if !s.ensurePrefetchTool(ctx, i, local, b) {
		return
	}
	started := s.Shell(ctx, i, prefetchDaemonCommand(remote, pkg), launchPrefetchTimeout).Out
	status := s.Shell(ctx, i, "su 0 sh "+remote+" status", 0).Out
	s.ReportLaunchPrefetch(i, settings, started, status)
}

// ReportLaunchPrefetch logs what the script said to "daemon" and "status", whichever way it was started.
func (s *Service) ReportLaunchPrefetch(i int, settings instsettings.Settings, started, status string) {
	if !settings.LaunchPrefetch {
		s.log().Infof("实例 %d 启动预读: 已按 %s 关闭", i, settings.Origin(instsettings.KeyLaunchPrefetch))
		return
	}
	if warn, msg := launchPrefetchReport(i, started, status); warn {
		s.log().Warnf("%s", msg)
	} else {
		s.log().Infof("%s", msg)
	}
}

// GuestPlan is what the guest program is asked to do for inst after the boot (guestctl.WorkPlan.Prefetch): start the
// prefetch with the package's tool, if the guest still has it from an earlier boot, or "off". "": it cannot, and
// SetupLaunchPrefetch says why or brings the tool.
func (s *Service) GuestPlan(inst *avd.Instance, settings instsettings.Settings) string {
	if spec, ok := engine.For(inst.Engine); !ok || !spec.Disk.Prefetch || !bridgeGuestSupported(inst.Config) {
		return ""
	}
	if !settings.LaunchPrefetch {
		return "off"
	}
	b, err := os.ReadFile(s.prefetchToolPath())
	if err != nil || prefetchToolCheck(b) != nil {
		return ""
	}
	return guestctl.ToolID(b)
}

// prefetchToolCheck: the package's tool is an x86_64 Linux executable (a damaged or wrong file is not pushed).
func prefetchToolCheck(b []byte) error {
	if len(b) == 0 || len(b) > 16<<20 {
		return fmt.Errorf("大小 %d 字节不对", len(b))
	}
	exe, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("不是 ELF: %w", err)
	}
	defer exe.Close()
	if exe.Class != elf.ELFCLASS64 || exe.Machine != elf.EM_X86_64 || (exe.Type != elf.ET_EXEC && exe.Type != elf.ET_DYN) {
		return errors.New("不是 x86_64 的可执行文件")
	}
	return nil
}

// ensurePrefetchTool makes the guest's tool the package's (b, read from local): pushed beside it and moved over it
// when the hashes differ. A replay running the old one goes on with it.
func (s *Service) ensurePrefetchTool(ctx context.Context, i int, local string, b []byte) bool {
	sumBytes := sha256.Sum256(b)
	sum := hex.EncodeToString(sumBytes[:])
	if sumOf(s.Shell(ctx, i, "sha256sum "+guestPrefetchTool+" 2>/dev/null", 0).Out) == sum {
		return true
	}
	if !s.Push(ctx, i, local, guestPrefetchTool+".new") {
		return false
	}
	if r := s.Shell(ctx, i, "chmod 755 "+guestPrefetchTool+".new && mv -f "+guestPrefetchTool+".new "+guestPrefetchTool, 0); r.Code != 0 {
		s.log().Warnf("实例 %d 启动预读: 换不了客体程序: %s", i, contract.OrText(contract.Tail(r.Out, 200), fmt.Sprintf("退出码 %d", r.Code)))
		return false
	}
	return true
}

// launchPrefetchReport judges `modavd-prefetch.sh daemon` + `status`: running when a watcher pid is listed. The
// message says what this boot's replay does and which manifests there are.
func launchPrefetchReport(i int, started, status string) (warn bool, msg string) {
	lines := parseStatusLines(status)
	if lines["watchers"] == "" {
		return true, fmt.Sprintf("实例 %d 启动预读没起来: %s", i, contract.Tail(strings.TrimSpace(started)+" / "+status, 300))
	}
	var manifests []string
	for _, line := range contract.OutputLines(status) {
		pkg, state, ok := strings.Cut(line, ":")
		state = strings.TrimSpace(state)
		if !ok || pkg == "watchers" || pkg == "boot" || state == "" {
			continue
		}
		manifests = append(manifests, pkg+"（"+prefetchManifestState(state)+"）")
	}
	text := fmt.Sprintf("实例 %d 启动预读: 守护已起（pid %s）；%s", i, lines["watchers"], prefetchBootState(lines["boot"]))
	if len(manifests) == 0 {
		return false, text + "；还没有清单（游戏开着 2 分钟后录）"
	}
	return false, text + "；清单: " + strings.Join(manifests, "，")
}

// prefetchBootState puts the script's "boot:" line into the log's language; one it does not know stays as it is.
func prefetchBootState(state string) string {
	switch {
	case state == "" || state == "not started":
		return "本次开机还没回放"
	case strings.HasPrefix(state, "none"):
		return "本次开机不回放（还没有够大的清单）"
	case strings.HasPrefix(state, "no-target "):
		return "本次开机不回放（指定应用没有够大的清单）: " + strings.TrimPrefix(state, "no-target ")
	case strings.HasPrefix(state, "pressure "):
		return "本次开机不回放（可用内存不足或内存压力高）: " + strings.TrimPrefix(state, "pressure ")
	case strings.HasPrefix(state, "replaying "):
		return "本次开机在后台回放 " + strings.TrimPrefix(state, "replaying ")
	case strings.HasPrefix(state, "replayed "):
		pkg, rest, _ := strings.Cut(strings.TrimPrefix(state, "replayed "), ":")
		return "本次开机已回放 " + pkg + "（" + strings.TrimSpace(rest) + "）"
	case strings.HasPrefix(state, "partial "):
		pkg, rest, _ := strings.Cut(strings.TrimPrefix(state, "partial "), ":")
		return "本次开机只回放了 " + pkg + " 的一部分（" + strings.TrimSpace(rest) + "）"
	case strings.HasPrefix(state, "stale "):
		return "本次开机的清单已过期（游戏更新过），删掉了，下次玩的时候重录: " + strings.TrimPrefix(state, "stale ")
	case strings.HasPrefix(state, "failed "):
		return "本次开机回放失败: " + strings.TrimPrefix(state, "failed ")
	}
	return state
}

// prefetchManifestState: "<n> MB, recorded <h> h ago" as 「<n> MB，<h> 小时前录的」.
func prefetchManifestState(state string) string {
	var mb, hours int
	if n, err := fmt.Sscanf(state, "%d MB, recorded %d h ago", &mb, &hours); err != nil || n != 2 {
		return state
	}
	return fmt.Sprintf("%d MB，%d 小时前录的", mb, hours)
}

func bridgeGuestSupported(cfg *avd.Ini) bool {
	for _, key := range []string{"abi.type", "hw.cpu.arch"} {
		switch strings.ToLower(cfg.Value(key)) {
		case "arm64", "arm64-v8a", "aarch64":
			return false
		}
	}
	return true
}

func sumOf(out string) string {
	f := strings.Fields(out)
	if len(f) == 0 || len(f[0]) != 64 || strings.Trim(f[0], "0123456789abcdef") != "" {
		return ""
	}
	return f[0]
}

func parseStatusLines(out string) map[string]string {
	lines := map[string]string{}
	for _, line := range contract.OutputLines(out) {
		key, value, _ := strings.Cut(line, ":")
		lines[key] = strings.TrimSpace(value)
	}
	return lines
}

func validAppPackage(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	segs := strings.Split(s, ".")
	if len(segs) < 2 {
		return false
	}
	for _, seg := range segs {
		if seg == "" {
			return false
		}
		for k, r := range seg {
			letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
			digit := r >= '0' && r <= '9'
			if k == 0 && !letter {
				return false
			}
			if k > 0 && !letter && !digit && r != '_' {
				return false
			}
		}
	}
	return true
}
