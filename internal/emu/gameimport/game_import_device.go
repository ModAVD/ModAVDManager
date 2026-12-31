// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"modavd/internal/emu/contract"
	"net"
	"os/exec"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
)

type importDevice struct {
	offline    *offlineSource
	storageDir string
	m          *Service
	serial     string
	bootID     string
	identity   suIdentity
	direct     bool                                                      // require explicit checks of the public storage layout for unknown ADB sources
	exec       func(ctx context.Context, args ...string) (string, error) // replaces adb in tests
	// fresh: this import made the connection to serial. One that was already on the script adb server belongs to
	// whoever made it and is not ours to drop.
	fresh bool
	// unauthorized: the device asks its user whether to allow debugging. The server keeps the transport meanwhile.
	unauthorized bool
	release      func() // release the source disk or the shared ADB connection and player
}

func (d importDevice) command(ctx context.Context, args ...string) *exec.Cmd {
	route := []string{"-P", strconv.Itoa(d.m.Root.ScriptAdbServerPort())}
	if d.serial != "" {
		route = append(route, "-s", d.serial)
	}
	cmd := exec.CommandContext(ctx, d.m.Root.AdbExe(), append(route, args...)...)
	cmd.Env = d.m.ADB.Env()
	host.HideConsoleCmd(cmd)
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func (d importDevice) output(ctx context.Context, args ...string) (string, error) {
	if d.exec != nil {
		return d.exec(ctx, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	cmd := d.command(ctx, args...)
	var msg bytes.Buffer
	cmd.Stderr = &msg
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", errs.Newf(errs.Timeout, "等待游戏导入设备响应超过 %d 分钟", 15).WithOutput(args[0])
		}
		if e := contract.CtxErr(ctx); e != nil {
			return "", e
		}
		// A failed batch can print partial results on stdout; keep the actual error.
		detail := contract.Tail(msg.String(), 400)
		if detail == "" {
			detail = contract.Tail(string(out), 400)
		}
		e := errs.WrapCause(errs.CodeOf(err), err, "游戏导入设备未能完成请求：%s")
		e.Output = strings.TrimSpace(fmt.Sprintf("adb %s: %s (%s)", args[0], e.Output, detail))
		return "", e
	}
	return string(out), nil
}

func (d importDevice) shell(ctx context.Context, s string) (string, error) {
	return d.output(ctx, "shell", "-T", "-n", d.script(s))
}

// Public resources are written by their destination app UID.
func (d importDevice) script(s string) string {
	if d.identity.set() {
		s = "exec su " + d.identity.args() + " sh -c " + importQuote(s)
	}
	// A server restart can reuse a transport ID. Bind each operation to both
	// the requested TCP endpoint and the same Android boot, including cleanup.
	if d.bootID != "" {
		s = "test \"$(cat /proc/sys/kernel/random/boot_id)\" = " + importQuote(d.bootID) + " || exit 75; " + s
	}
	return s
}

func (m *Service) connectImportDevice(ctx context.Context, port int) (importDevice, error) {
	r, err := m.Root.SnapshotRuntime()
	if err != nil {
		return importDevice{}, err
	}
	m = m.withRuntime(r)
	d := importDevice{m: m}
	up, err := m.ADB.EnsureScriptServer(ctx, 20*time.Second)
	if err != nil {
		return d, err
	}
	if !up {
		return d, errs.New(errs.NotReady, "游戏导入所需的设备连接服务尚未就绪")
	}
	serial := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	// LDPlayer can leave its previous TCP transport offline across a reboot.
	// Remove only a stale record for this endpoint. Other devices share the server.
	devices, err := d.output(ctx, "devices")
	if err != nil {
		return d, err
	}
	for line := range strings.SplitSeq(devices, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == serial && f[1] == "offline" {
			if _, err := d.output(ctx, "disconnect", serial); err != nil {
				return d, err
			}
			break
		}
	}
	msg, err := d.output(ctx, "connect", serial)
	if err != nil {
		return d, err
	}
	d.serial = serial
	d.fresh, d.unauthorized = connectIsNew(msg), connectUnauthorized(msg)
	id, err := d.shell(ctx, "cat /proc/sys/kernel/random/boot_id")
	if err != nil {
		e := errs.WrapCause(errs.NotReady, err, "无法连接游戏导入设备：%s")
		e.Output = strings.TrimSpace(serial + ": " + strings.TrimSpace(msg) + "\n" + e.Output)
		return d, e
	}
	id = strings.TrimSpace(id)
	decoded, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	if err != nil || len(decoded) != 16 {
		return d, errs.Newf(errs.NotReady, "无法确认端口 %d 对应的设备是否已开机", port).WithOutput(serial + ": " + id)
	}
	d.bootID = id
	return d, nil
}

// importPortConflict reports whether a source's adb port belongs to ModAVD: one of the instances' ports, the default
// adb server's 5037, or one of the reserved adb server ports.
func importPortConflict(port int, instancePorts map[int]bool, reserved ...int) bool {
	return instancePorts[port] || port == 5037 || slices.Contains(reserved, port)
}

// connectIsNew reads the reply of `adb connect`: "connected to <serial>" made the connection,
// "already connected to <serial>" found one.
func connectIsNew(reply string) bool {
	return strings.HasPrefix(strings.TrimSpace(reply), "connected to ")
}

// connectUnauthorized: the transport was made, but the device has yet to accept this computer's key.
func connectUnauthorized(reply string) bool {
	return strings.HasPrefix(strings.TrimSpace(reply), "failed to authenticate to ")
}

// disconnect drops the transport this import created from the script adb server, which every script on the machine
// shares; a connection that was there already is left alone. Failing only leaves the connection where it was, so it
// is logged.
func (d importDevice) disconnect() {
	if d.release != nil {
		d.release()
		return
	}
	if d.serial == "" || !d.fresh {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server := d
	server.serial = ""
	if _, err := server.output(ctx, "disconnect", d.serial); err != nil {
		d.m.log().Warnf("未能断开与游戏来源设备的连接")
		d.m.log().Infof("%s: %s", d.serial, errs.LogText(err))
	}
}

// A stopped vendor instance can supply both the app list and the import
// without a boot. Keep the same source and handles until disconnect.
var tryOffline = openOffline

func engineCreated(pid uint32) time.Time {
	p, ok := host.ProcessIdentity(pid)
	if !ok || p.PID != pid {
		return time.Time{}
	}
	return p.StartedAt()
}

var acquirePlayer = gamesource.AcquirePlayer

func (m *Service) gameSource(ctx context.Context, source gamesource.Source, target int) (importDevice, error) {
	if source.Kind == "mumu" || source.Kind == "ldplayer" {
		if d, err := tryOffline(ctx, source); err == nil {
			m.log().Debugf("game import: %s %d source=disk", source.Kind, source.Index)
			return d, nil
		} else {
			m.log().Debugf("game import: %s %d source=adb (disk: %T)", source.Kind, source.Index, err)
		}
		if err := contract.CtxErr(ctx); err != nil {
			return importDevice{}, err
		}
	}
	return m.gameSourceStarting(ctx, source, target, true)
}

// gameSourceConnected is gameSource for a source that must not be started: it connects only while the source is
// running and refuses one that is off with not_ready (the estimate; browsing and the import keep gameSource).
func (m *Service) gameSourceConnected(ctx context.Context, source gamesource.Source, target int) (importDevice, error) {
	return m.gameSourceStarting(ctx, source, target, false)
}

// gameSourceStarting connects to the source emulator on the script adb server. start: the source may be started
// when it is off (browsing and the import do); without it, one that is off is refused, never started. A failure
// drops the connection it made.
func (m *Service) gameSourceStarting(ctx context.Context, source gamesource.Source, target int, start bool) (_ importDevice, failure error) {
	if source.Kind == "adb" {
		if !source.DirectADB() {
			return importDevice{}, errs.New(errs.InvalidArgument, "请重新连接源设备")
		}
		return m.directDevice(ctx, source.Index, source.Install)
	}
	// A ModAVD instance of this root uses the root's own port; selecting it
	// starts it when it is off, like a vendor emulator. target is the instance the
	// import would go into (noImportTarget: none); only a local source looks at it.
	if source.Kind == "modavd" {
		srcIn, err := m.checkLocalSource(source)
		if err != nil {
			return importDevice{}, err
		}
		// Refused before the source starts: the import would end in importDirection anyway.
		if err := m.checkImportTarget(srcIn, target); err != nil {
			return importDevice{}, err
		}
		if start {
			if _, err := m.ensureInstanceRunning(ctx, source.Index); err != nil {
				return importDevice{}, err
			}
		} else if _, running, err := m.qemuOf(source.Index); err != nil {
			return importDevice{}, err
		} else if !running {
			return importDevice{}, errs.New(errs.NotReady, "源模拟器没有在运行，没法估算")
		}
		return m.connectInstance(ctx, source.Index)
	}
	p, release, err := acquirePlayer(ctx, source, start, engineCreated)
	if err != nil {
		return importDevice{}, err
	}
	defer func() {
		if failure != nil {
			release()
		}
	}()
	if importPortConflict(p.Port, m.Root.Ports().InstancePorts(), m.Root.ScriptAdbServerPort(), m.Root.AdbServerPort()) {
		return importDevice{}, errs.Newf(errs.PortConflict, "源实例端口 %d 与 ModAVD 冲突", p.Port)
	}
	// An instance can be in the vendor's running list before Android has started
	// its adb and package services. Wait for those before presenting its apps.
	deadline, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var last error
	for {
		d, err := m.acquireADBSource(deadline, p.Port)
		if err == nil {
			var state string
			state, err = d.shell(deadline, "getprop sys.boot_completed; pm path --user 0 android")
			if err == nil && strings.HasPrefix(strings.ReplaceAll(strings.TrimSpace(state), "\r", ""), "1\npackage:") {
				drop := d.release
				d.release = func() { drop(); release() }
				return d, nil
			}
		} else if errs.CodeOf(err) != errs.NotReady && deadline.Err() == nil {
			d.disconnect()
			return importDevice{}, err
		}
		d.disconnect()
		if err != nil {
			last = err
		}
		select {
		case <-deadline.Done():
			if ctx.Err() != nil {
				return importDevice{}, contract.CtxErr(ctx)
			}
			msg := errs.Newf(errs.Timeout, "等待 %s 实例 %d 的 Android 服务超时", source.Kind, source.Index)
			if last != nil {
				msg.WithAdvice(last.Error())
			}
			return importDevice{}, msg
		case <-time.After(2 * time.Second):
		}
	}
}

func packageList(ctx context.Context, d importDevice, flags string) ([]string, error) {
	if d.offline != nil {
		if len(d.offline.apps) == 0 {
			return []string{}, nil
		}
		return slices.Sorted(maps.Keys(d.offline.apps)), nil
	}
	out, err := d.shell(ctx, "pm list packages "+flags+" --user 0")
	if err != nil {
		return nil, err
	}
	pkgs := []string{}
	for _, line := range strings.Fields(out) {
		p, ok := strings.CutPrefix(line, "package:")
		if !ok || !validPackageName(p) {
			return nil, errs.New(errs.Internal, "无法识别源设备返回的应用列表").WithOutput(fmt.Sprintf("pm list packages: %q", line))
		}
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	return pkgs, nil
}

// appRunning asks the guest, read-only, for the names of its processes (Toybox ps; NAME is argv[0], so a service of
// the app is "<package>:<service>"). The app runs when one of them is the package or starts with "<package>:". An
// answer that is not a process list (no ps -A, adb trouble) is an error rather than a guess.
func appRunning(ctx context.Context, d importDevice, pkg string) (bool, error) {
	if d.offline != nil {
		return false, nil
	}
	out, err := d.shell(ctx, "ps -A -o NAME; echo exit:$?")
	if err != nil {
		return false, err
	}
	var names []string
	for line := range strings.SplitSeq(out, "\n") {
		if line = strings.TrimSpace(line); line != "" && line != "NAME" {
			names = append(names, line)
		}
	}
	if n := len(names); n < 2 || names[n-1] != "exit:0" {
		return false, errs.Newf(errs.Internal, "导入前无法确认游戏 %s 是否已退出，没能识别原因", pkg).
			WithOutput(contract.Tail(out, 200)).WithAdvice("退出两边的游戏后再导入")
	}
	for _, name := range names {
		if name == pkg || strings.HasPrefix(name, pkg+":") {
			return true, nil
		}
	}
	return false, nil
}

// checkGamesStopped refuses to start while any of the games is running on the target (it would be writing the
// resources being merged) or on the source (its files would change during the copy). It never stops a game.
func checkGamesStopped(ctx context.Context, src, dst importDevice, games []ImportGame) error {
	for _, g := range games {
		running, err := appRunning(ctx, dst, g.Package)
		if err != nil {
			return err
		}
		if running {
			return errs.Newf(errs.PrecheckFailed, "目标实例上的 %s 正在运行，请先退出游戏再导入", g.Package)
		}
	}
	for _, g := range games {
		running, err := appRunning(ctx, src, g.Package)
		if err != nil {
			return err
		}
		if running {
			return errs.Newf(errs.PrecheckFailed, "源模拟器上的 %s 正在运行，请先退出游戏再导入", g.Package)
		}
	}
	return nil
}
func (m *Service) SourcePackages(ctx context.Context, source gamesource.Source) ([]string, error) {
	d, err := m.gameSource(ctx, source, noImportTarget)
	if err != nil {
		return nil, err
	}
	pkgs, err := packageList(ctx, d, "-3")
	d.finishBrowse(ctx, source, err)
	return pkgs, err
}

func importQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

// Pin the physical directory before reading it. A link in a selected ancestor
// must not turn a public-storage selection into a read from elsewhere.
func importPublicCD(dir string) string {
	rel := strings.TrimPrefix(dir, "/sdcard/")
	return "cd -P /sdcard && base=$PWD && cd -P " + importQuote("./"+rel) + " && [ \"$PWD\" = \"$base\"/" + importQuote(rel) + " ]"
}

func resourcePath(s string) bool {
	return fs.ValidPath(s) && s != "." && !strings.Contains(s, "\\") && strings.IndexFunc(s, unicode.IsControl) < 0
}

type ResourceEntry struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
}

func listResourceDir(ctx context.Context, d importDevice, base, rel string) ([]ResourceEntry, error) {
	dir := base
	if rel != "" {
		if !resourcePath(rel) {
			return nil, errs.New(errs.InvalidArgument, "请选择这个游戏自己的资源目录")
		}
		dir = path.Join(base, rel)
	}
	if d.offline != nil {
		entries, err := d.offline.list(dir)
		return entries, offlineFailure(err)
	}
	if d.direct && rel == "" {
		if err := checkPublicFolder(ctx, d, base); err != nil {
			return nil, err
		}
	}
	// Only offer ordinary files and directories under the resolved public path.
	// find -printf isn't available on Android 9. An empty NUL record separates
	// the two lists; names from find are always nonempty and start with "./".
	find := "find . -mindepth 1 -maxdepth 1"
	out, err := d.shell(ctx, "cd /sdcard/Android && if [ -d "+importQuote(dir)+" ]; then "+importPublicCD("/sdcard/Android/"+dir)+" && "+find+" -type d -print0 && printf '\\0' && "+find+" -type f -print0; elif [ -e "+importQuote(dir)+" ]; then exit 1; fi")
	if err != nil {
		return nil, err
	}
	entries := []ResourceEntry{}
	directory := true
	for record := range strings.SplitSeq(out, "\x00") {
		if record == "" {
			directory = false
			continue
		}
		name, ok := strings.CutPrefix(record, "./")
		if ok && !strings.Contains(name, "/") && resourcePath(name) {
			entries = append(entries, ResourceEntry{name, directory})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

func (m *Service) SourceFiles(ctx context.Context, source gamesource.Source, pkg, rel string, target int) ([]ResourceEntry, error) {
	if !validPackageName(pkg) {
		return nil, errs.New(errs.InvalidArgument, "请选择第三方应用")
	}
	d, entries, err := prepareSource(ctx, m, source, target, func(d importDevice) ([]ResourceEntry, error) {
		pkgs, err := packageList(ctx, d, "-3")
		if err != nil {
			return nil, err
		}
		if !slices.Contains(pkgs, pkg) {
			return nil, errs.New(errs.InvalidArgument, "请选择第三方应用")
		}
		if d.direct && rel == "" {
			if _, err := sourceAPKs(ctx, d, pkg); err != nil {
				return nil, err
			}
			if err := checkPublicFolder(ctx, d, "obb/"+pkg); err != nil {
				return nil, err
			}
		}
		return listResourceDir(ctx, d, "data/"+pkg, rel)
	})
	if err == nil {
		d.finishBrowse(ctx, source, nil)
	}
	return entries, err
}

// Register successful page reads before dropping their last device handle.
// One-shot callers have no browse ID and release their source immediately.
func (d importDevice) finishBrowse(ctx context.Context, source gamesource.Source, err error) {
	if source.Kind == "modavd" {
		return
	}
	if err == nil && ctx.Err() == nil && source.BrowseID != "" {
		gamesource.HoldPlayer(source)
	}
	d.disconnect()
}

var errOfflineRead = errors.New("offline game source unavailable")

func offlineFailure(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errOfflineRead, err)
}

// Retry only a disk read, once, before installing an APK or publishing files.
// Release the disk handles first so the emulator can open its images for writing.
func prepareSource[T any](ctx context.Context, m *Service, source gamesource.Source, target int, read func(importDevice) (T, error)) (importDevice, T, error) {
	d, err := m.gameSource(ctx, source, target)
	var result T
	if err != nil {
		return importDevice{}, result, err
	}
	result, err = read(d)
	if d.offline != nil && errors.Is(err, errOfflineRead) && ctx.Err() == nil {
		d.disconnect()
		m.log().Debugf("game import: %s %d source=adb after disk preflight", source.Kind, source.Index)
		d, err = m.gameSourceStarting(ctx, source, target, true)
		if err == nil {
			result, err = read(d)
		}
	}
	if err != nil && source.Kind != "modavd" {
		d.disconnect()
		var zero T
		return importDevice{}, zero, err
	}
	return d, result, err
}
