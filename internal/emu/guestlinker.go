package emu

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/guestpatch"
	"modavd/internal/lnkfix"
)

// The linker64 symbol-name alias (ModAVD/ModAVD#580). A security SDK opens the x86_64 /apex/com.android.runtime/bin/
// linker64 itself and reads its .symtab/.strtab to find the loaded-library list by the API 34 name __dl__ZL6solist.
// API 37's LLVM LTO build renamed it (__dl__ZL11solist_head.llvm.<digits>), and the SDK then calls solist_get_head()
// instead: an arm64 game's translated call lands in x86_64 code and hangs. internal/lnkfix makes a copy of the image's
// linker with only those names rewritten; this file mounts that copy over the original.
//
// Play boots mount before zygote starts. On legacy images and during a module update the fallback must mount
// inside zygote64's namespace after boot. The copy in /data/local/tmp survives a reboot, and a
// host record of "original hash -> copy hash" lets the next boot skip pulling and patching it. Once mounted it cannot
// be unmounted in the same boot (busy): nothing here unmounts, the shutdown takes it away.
//
// The fallback runs after the boot, before a game is started: only app processes started after the mount
// see it, and an app already running neither sees it nor needs it. Failures (no root, no zygote64, no nsenter, a hash
// that does not match) are logged and never fail the boot.

const (
	linkerImagePath       = "/apex/com.android.runtime/bin/linker64"
	linkerAliasPath       = "/data/local/tmp/linker64.alias"
	linkerAliasCacheName  = "linker64.alias"             // the host's copy, in <root>\guest-patches
	linkerAliasRecordName = "modavd-linker64-alias.json" // the host's note, in the instance directory
	linkerAliasTimeout    = 120 * time.Second
)

// linkerProbeScript prints what the step needs to know before it starts: the zygote64 PID (the mount namespace to
// enter), whether su gives root, and where nsenter is. Each line is tagged; a missing tag is a failed probe.
const linkerProbeScript = `echo "zygote=$(pidof zygote64)"; echo "uid=$(su 0 id -u 2>&1)"; echo "nsenter=$(command -v nsenter)"`

// linkerStateScript prints the image linker's hash and the copy's hash in /data/local/tmp ("" when there is none).
const linkerStateScript = `echo "orig=$(sha256sum ` + linkerImagePath + ` | cut -d' ' -f1)"; ` +
	`echo "alias=$(sha256sum ` + linkerAliasPath + ` 2>/dev/null | cut -d' ' -f1)"`

// linkerLabelCommand gives the copy the original's owner (0:2000), mode and SELinux label, so the mount reads like
// the image's file.
const linkerLabelCommand = `su 0 sh -c 'chown 0:2000 ` + linkerAliasPath + ` && chmod 755 ` + linkerAliasPath +
	` && chcon u:object_r:system_linker_exec:s0 ` + linkerAliasPath + `'`

// linkerAliasRecord is the host's note of the copy in the guest: the image linker it was made from and the copy's
// hash. A copy that still matches both is mounted without pulling and patching again.
type linkerAliasRecord struct {
	OrigSHA256 string `json:"orig_sha256"`
	FixSHA256  string `json:"fix_sha256"`
}

// readLinkerAliasRecord reads path; ok=false when it is missing or not a complete record.
func readLinkerAliasRecord(path string) (r linkerAliasRecord, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return linkerAliasRecord{}, false
	}
	if json.Unmarshal(b, &r) != nil || !isSHA256Hex(r.OrigSHA256) || !isSHA256Hex(r.FixSHA256) {
		return linkerAliasRecord{}, false
	}
	return r, true
}

// writeLinkerAliasRecord writes r to path (the next boot's reuse).
func writeLinkerAliasRecord(path string, r linkerAliasRecord) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// linkerAliasIO is what mountLinkerAlias works through: the instance's adb in Manager, a fake guest in tests. cache is
// the host's copy of the patched linker, record the host's original-to-copy note.
type linkerAliasIO struct {
	guestIO
	cache  string
	record string
	play   *linkerAliasRecord // verified host alias for the Play namespace fallback
}

// linkerAliasState is what the step knows when it ends: a mount command that was sent but could not be checked is
// not the same as no mount.
type linkerAliasState int

const (
	// linkerAliasNotMounted: no mount is in effect: nothing was done, or the check after it saw the original linker.
	linkerAliasNotMounted linkerAliasState = iota
	// linkerAliasMounted: checked, the image linker has the copy's hash.
	linkerAliasMounted
	// linkerAliasUnknown: the mount command was sent but the guest could not be checked afterwards; it may be mounted.
	linkerAliasUnknown
)

// EnsureLinkerAlias mounts the linker64 symbol-name alias on an API 37 x86_64 instance (ModAVD/ModAVD#580), next to
// the guest library fixes after boot. It does nothing on any other image. Every failure is only logged: the boot goes
// on without the alias. The returned state is linkerAliasUnknown when the mount was sent but could not be checked:
// the guest may have it, and a start must not report ready then.
func (m *Manager) EnsureLinkerAlias(ctx context.Context, inst *avd.Instance) linkerAliasState {
	if !linkerAliasApplies(inst) {
		return linkerAliasNotMounted
	}
	fx := m.linkerIO(ctx, inst)
	if inst.NextPlay() {
		if rec, ok := readLinkerAliasRecord(fx.record); ok {
			if playAliasMounted(fx, rec.FixSHA256) {
				m.Log.Infof("实例 %d 的 zygote64 已使用 linker64 别名（sha256 %s）", inst.Index, rec.FixSHA256)
				return linkerAliasMounted
			}
			fx.cache = playAliasCache(fx.cache, rec.OrigSHA256)
			fx.play = &rec
		}
	}
	return m.mountLinkerAlias(ctx, inst.Index, fx)
}

func (m *Manager) linkerIO(ctx context.Context, inst *avd.Instance) linkerAliasIO {
	return linkerAliasIO{
		guestIO: m.guestIO(ctx, inst.Index),
		cache:   filepath.Join(m.Root.GuestPatchDir(), linkerAliasCacheName),
		record:  filepath.Join(inst.Dir, linkerAliasRecordName),
	}
}

// linkerAliasApplies: the API 37 x86_64 image, the only one whose linker has the renamed solist names.
func linkerAliasApplies(inst *avd.Instance) bool {
	if inst == nil || inst.Config == nil {
		return false
	}
	abi := inst.Config.Value("abi.type")
	if abi == "" {
		abi = "x86_64"
	}
	return abi == "x86_64" && guestImageOf(inst) == guestpatch.ImageAPI37
}

// linkerProbe is linkerProbeScript's answer.
type linkerProbe struct {
	zygote  string // first zygote64 PID, "" when it does not run
	root    bool   // su 0 gave uid 0
	nsenter string // path, "" when not installed
	ok      bool   // the script answered at all
}

// parseLinkerProbe reads linkerProbeScript's tagged lines.
func parseLinkerProbe(out string) linkerProbe {
	var p linkerProbe
	for _, line := range outputLines(out) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "zygote="):
			p.zygote, _, _ = strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "zygote=")), " ")
			p.ok = true
		case strings.HasPrefix(line, "uid="):
			p.root = strings.TrimSpace(strings.TrimPrefix(line, "uid=")) == "0"
			p.ok = true
		case strings.HasPrefix(line, "nsenter="):
			p.nsenter = strings.TrimSpace(strings.TrimPrefix(line, "nsenter="))
			p.ok = true
		}
	}
	return p
}

// parseLinkerState reads linkerStateScript's two hashes ("" for a missing copy).
func parseLinkerState(out string) (orig, alias string) {
	for _, line := range outputLines(out) {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "orig="); ok {
			orig = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "alias="); ok {
			alias = strings.TrimSpace(v)
		}
	}
	return orig, alias
}

// mountLinkerAlias runs the step: probe zygote64/root/nsenter, reuse the copy when the record still matches, otherwise
// pull the image's linker, patch it, push the copy and label it, bind-mount it in zygote64's namespace and verify the
// mounted hash. The state says what the check established: mounted, not mounted, or unknown (the mount was sent but
// the guest could not be checked, so it may be in effect).
func (m *Manager) mountLinkerAlias(ctx context.Context, i int, fx linkerAliasIO) linkerAliasState {
	if err := ctx.Err(); err != nil {
		return linkerAliasNotMounted
	}
	probe := fx.shell(linkerProbeScript, 0)
	p := parseLinkerProbe(probe.Out)
	switch {
	case !p.ok:
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 读不出客体现状: %s", i, orText(tail(probe.Out, 200), "无输出"))
		return linkerAliasNotMounted
	case p.zygote == "":
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 客体里找不到 zygote64 进程", i)
		return linkerAliasNotMounted
	case !p.root:
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 取不到 root（su 0 不可用）", i)
		return linkerAliasNotMounted
	case p.nsenter == "":
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 客体里没有 nsenter", i)
		return linkerAliasNotMounted
	}

	state := fx.shell(linkerStateScript, 0)
	orig, alias := parseLinkerState(state.Out)
	if !isSHA256Hex(orig) {
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 读不出 %s 的哈希: %s", i, linkerImagePath,
			orText(tail(state.Out, 200), "无输出"))
		return linkerAliasNotMounted
	}
	fix := ""
	if rec, ok := readLinkerAliasRecord(fx.record); ok && rec.OrigSHA256 == orig && rec.FixSHA256 == alias {
		fix = rec.FixSHA256
		m.Log.Infof("实例 %d linker64 符号名补丁: %s 里的副本还在（sha256 %s），直接挂", i, linkerAliasPath, fix)
	}
	if fix == "" {
		var ok bool
		if fix, ok = m.makeLinkerAlias(i, fx, orig); !ok {
			return linkerAliasNotMounted
		}
	}

	mount := fx.shell("su 0 sh -c 'nsenter -t "+p.zygote+" -m -- mount -o bind "+linkerAliasPath+" "+linkerImagePath+"'",
		linkerAliasTimeout)
	verify := fx.shell("su 0 sh -c 'nsenter -t "+p.zygote+" -m -- sha256sum "+linkerImagePath+"'", 0)
	got := ""
	if f := strings.Fields(verify.Out); len(f) > 0 {
		got = f[0]
	}
	if got == fix {
		if mount.Code != 0 {
			m.Log.Infof("实例 %d linker64 符号名补丁本次开机之前已挂上（sha256 %s，zygote64 PID %s）", i, fix, p.zygote)
		} else {
			m.Log.Infof("实例 %d linker64 符号名补丁已挂上（sha256 %s，zygote64 PID %s）", i, fix, p.zygote)
		}
		return linkerAliasMounted
	}
	if got == orig {
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 挂载后核对还是原文件（%s）: %s", i, orig,
			orText(tail(mount.Out, 200), "挂载命令没有输出"))
		return linkerAliasNotMounted
	}
	m.Log.Warnf("实例 %d linker64 符号名补丁挂没挂上不确定: 挂载命令已发出，核对没通过（%s，要 %s）：可能已经挂上，再运行一次 start 核对，或重启实例: %s",
		i, orText(got, "无输出"), fix, orText(tail(mount.Out, 200), "挂载命令没有输出"))
	return linkerAliasUnknown
}

// makeLinkerAlias pulls the image's linker, patches it (lnkfix.Patch), pushes the copy and labels it like the
// original, and records the hashes. fix is the copy's hash; ok=false: logged, and there is nothing to mount.
func (m *Manager) makeLinkerAlias(i int, fx linkerAliasIO, orig string) (fix string, ok bool) {
	if fx.play != nil {
		// The shell can see the module bind even if zygote does not. Reuse
		// the host copy instead of patching an already modified ELF again.
		orig, fix = fx.play.OrigSHA256, fx.play.FixSHA256
		if fileSHA256(fx.cache) != fix {
			m.Log.Warnf("linker64 别名校验失败")
			return "", false
		}
	} else {
		fix, ok = m.buildLinkerAlias(i, fx, orig)
		if !ok {
			return "", false
		}
	}
	push := fx.adb(linkerAliasTimeout, "push", fx.cache, linkerAliasPath)
	if push.Code != 0 {
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 推送副本失败: %s", i, tail(push.Out, 200))
		return "", false
	}
	if label := fx.shell(linkerLabelCommand, 0); label.Code != 0 {
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 设置副本的属主、权限或 SELinux 标签失败: %s", i, tail(label.Out, 200))
		return "", false
	}
	if err := writeLinkerAliasRecord(fx.record, linkerAliasRecord{OrigSHA256: orig, FixSHA256: fix}); err != nil {
		m.Log.Warnf("实例 %d linker64 符号名补丁: 记下副本哈希失败（下次会重新生成）: %v", i, err)
	}
	m.Log.Infof("实例 %d 已生成 linker64 符号名副本（sha256 %s），推到 %s", i, fix, linkerAliasPath)
	return fix, true
}

// buildLinkerAlias is also used before the first Play boot has a working su.
func (m *Manager) buildLinkerAlias(i int, fx linkerAliasIO, orig string) (fix string, ok bool) {
	if err := os.MkdirAll(filepath.Dir(fx.cache), 0o755); err != nil {
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 本机建目录失败: %v", i, err)
		return "", false
	}
	local := filepath.Join(filepath.Dir(fx.cache), fmt.Sprintf("%s-%d-%d.orig", linkerAliasCacheName, os.Getpid(), i))
	defer os.Remove(local)
	res := fx.adb(linkerAliasTimeout, "pull", linkerImagePath, local)
	if res.Code != 0 || !regularFile(local) {
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 从客体拉 %s 失败: %s", i, linkerImagePath, tail(res.Out, 200))
		return "", false
	}
	data, err := os.ReadFile(local)
	if err != nil {
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 读拉下来的 linker64 失败: %v", i, err)
		return "", false
	}
	if got := guestpatch.SHA256Hex(data); got != orig {
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 拉下来的 linker64 哈希不对（%s，客体说是 %s）", i, got, orig)
		return "", false
	}
	out, result, err := lnkfix.Patch(data)
	if err != nil {
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 生成副本失败: %v", i, err)
		return "", false
	}
	switch result.Status {
	case lnkfix.Unchanged:
		m.Log.Infof("实例 %d linker64 符号名补丁不需要: %s", i, orText(result.Reason, "老名字已经在"))
		return "", false
	case lnkfix.Changed:
	default:
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: %s（%s）", i, result.Status, result.Reason)
		return "", false
	}
	fix = guestpatch.SHA256Hex(out)
	if err := writeFileReplace(fx.cache, out, fmt.Sprintf("%d-%d", os.Getpid(), i)); err != nil {
		m.Log.Warnf("实例 %d linker64 符号名补丁没挂: 本机写副本失败: %v", i, err)
		return "", false
	}
	return fix, true
}
