package emu

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"modavd/internal/emu/guestfix"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/guest"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/instsettings"
)

const (
	guestFixScriptTimeout = 60 * time.Second
	frameworkBackTimeout  = 120 * time.Second
)

// guestLibFixes uses the instance's configured image and ABI, never the host OS. The instance was read successfully
// by the start path, so use that snapshot instead of opening config.ini a second time; a missing abi.type is the
// legacy x86_64 default used by the manager's bridge support checks. settings (the instance's modavd.toml) leaves out
// the patches switched off there.
//
// The API 37 image has no libfix.sh patch: its guest patch is the linker64 symbol-name alias (guestfix.go), so
// this returns no profiles and no error for it.
func (m *Manager) guestLibFixes(inst *avd.Instance, settings instsettings.Settings) ([]guestpatch.Profile, error) {
	if inst == nil || inst.Config == nil {
		return nil, fmt.Errorf("读取实例客体架构: 实例配置为空")
	}
	abi := inst.Config.Value("abi.type")
	if abi == "" {
		abi = "x86_64"
	}
	image := guestfix.ImageOf(inst)
	profiles := guestpatch.ForImage(image, abi, guestfix.PatchOptions(settings))
	if len(profiles) == 0 {
		if image == guestpatch.ImageAPI37 {
			return nil, nil
		}
		if abi == "arm64-v8a" {
			return nil, fmt.Errorf("ARM64 客体直接跑 ARM 代码，没有 ARM 转译层；API35 的 Vulkan 补丁也尚未验收，保留镜像原库，" +
				"不套用 API34 补丁，也不挂载或重启 zygote")
		}
		return nil, fmt.Errorf("客体镜像 %q（架构 %q）没有适用的客体库补丁", image, abi)
	}
	return profiles, nil
}

// logGuestPatchSwitches says, once per start, which optional guest library patches settings turned away from their
// default, and by what (instsettings.Settings.Origin).
func (m *Manager) logGuestPatchSwitches(i int, settings instsettings.Settings) {
	if !settings.GfxWatchdogPatch {
		m.Log.Infof("实例 %d 客体图形库看门狗补丁: 已按 %s 关闭，这次开机不挂", i, settings.Origin(instsettings.KeyGfxWatchdogPatch))
	}
	if !settings.NDKTablePatch {
		m.Log.Infof("实例 %d ARM 转译层二级翻译表补丁: 已按 %s 关闭，这次开机挂不含它的转译层补丁", i,
			settings.Origin(instsettings.KeyNDKTablePatch))
	}
}

// ensureGuestFixes bind-mounts the patched guest libraries made on this host over the image's own and restarts
// zygote once, for verified API34 x86_64 guests (internal/guestpatch):
//   - the Vulkan encoder /vendor/lib64/libvulkan_enc.so (AUTO-MAS _ensure_vulkan_fix; launcher -VulkanFix; user
//     10-16): Star Rail's descriptor templates (khrfix) and Endfield's unlocked vkBindImageMemory lookups (bindlock);
//   - the ARM translation layer /system/lib64/libndk_translation.so (ModAVD/ModAVD#131): WFE, WFI, SEV and SEVL run as
//     NOP instead of SIGILL (Unity 6 spin locks, World of Airports). zygote loads it before it forks any app, with or
//     without the execution bridge (whose shim opens the same path and hands apps off the gate list back to it).
//     Unless modavd.toml's guest.ndk_table_patch is false, its second-level translation table is a quarter the size on
//     top (ndkfix table.go): another cache file and hash for the same target, picked at each start;
//   - the graphics library /vendor/lib64/libandroidemu.so (internal/hmfix), unless modavd.toml's
//     guest.gfx_watchdog_patch is false: no gfxstream watchdog thread in GL / Vulkan processes, which costs games 1–5 %
//     of a core and only logs.
//
// Games that use none of these paths are unaffected. ARM64 guests run ARM code natively, and API35's Vulkan has not
// been validated: they keep their original libraries.
//
//   - libfix.sh first checks every library: whether this boot already has something mounted over it (nothing to do
//     then), and the image library's hash against the profile; the patched copies are cached in the guest's
//     /data/local/tmp, so the next boot mounts them without an upload. All of them are mounted in one run, followed
//     by the one zygote restart (a mount left without it would read as done while zygote runs the old file).
//   - Without a guest cache the host copy in <root>\guest-patches is pushed; without that, the guest's own library is
//     pulled and patched here (patchedGuestLibrary). The patched files are never shipped.
//   - An instance that was already running (setupAdopted) is only checked: the zygote restart would end the game. A
//     missing fix is a warning then (it reaches StartResult.Warnings), since that whole boot runs without it.
//   - A boot whose setup an earlier start left unfinished (setupOwed) may have been put to use since: AUTO-MAS
//     launched a game on it, an MCP client went on with it (install_apk among others), a user plays in the window.
//     Each libfix.sh run that may mount first passes owedMountGate (no install holds the guest lock, and
//     guestfix.MountAllowed finds the guest unused: home screen, SystemUI or nothing in front); otherwise nothing is
//     mounted and, when a fix is still missing, pending=true: the setup marker stays and the result says
//     SetupPending, so a start after the app is closed or the install is done (before until, the marker's deadline)
//     mounts it, or the next boot does.
//
// The mounts write nothing to the image: they end with the guest's shutdown (libfix.sh revert takes them away within a
// boot). An instance with a writable system image (the execution bridge's) also gets the fixes written into its own
// overlay after the boot (guestbake.go), so that its next boots find them there and skip the mount and the restart.
// Failures are only logged. Returns whether zygote was restarted, whether a fix is still owed, and the short names
// of the fixes mounted in this run.
func (m *Manager) ensureGuestFixes(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, mode bootSetup,
	until time.Time) (restarted, pending bool, mounted []string) {
	i := inst.Index
	profiles, err := m.guestLibFixes(inst, settings)
	if err != nil {
		m.Log.Warnf("实例 %d 客体库补丁未执行: %v", i, err)
		return false, false, nil
	}
	if len(profiles) == 0 {
		return false, false, nil // this image has no libfix.sh patch (API 37: guestfix.go)
	}
	m.logGuestPatchSwitches(i, settings)
	if mode == setupAdopted {
		res := m.shell(ctx, i, guestfix.CheckScript(profiles), 0)
		for _, r := range guestfix.CheckReports(i, res.Out, profiles) {
			m.logReport(r)
		}
		return false, false, nil
	}
	remote, ok := m.pushGuestScript(ctx, i, guest.LibFix)
	if !ok {
		m.Log.Warnf("实例 %d 客体库补丁没挂: 推送客体脚本失败", i)
		return false, false, nil
	}
	g := m.guestIO(ctx, i)
	return m.mountGuestFixes(ctx, i, guestFixIO{
		guestIO: g,
		remote:  remote,
		image:   guestfix.BakeImageID(inst.Dir),
		library: func(p guestpatch.Profile) string { return m.patchedGuestLibrary(ctx, i, p) },
		waitBack: func(uiBefore string) bool {
			return m.waitFrameworkBack(ctx, g, uiBefore, frameworkBackTimeout)
		},
	}, profiles, mode == setupOwed, until)
}

// earlyGuestFixes mounts the guest library fixes of a launched boot while that boot is still on its way: adb answers,
// zygote runs, sys.boot_completed is not 1 yet. The zygote restart then cuts short a framework start nobody has seen,
// and a window stays under the boot cover until the restarted framework is up, instead of the home screen going
// away and coming back after the boot (11-15). Measured on a 1080p instance: adb answers about 11 s after the launch,
// the boot completes about 5 s later.
//
// done=false: the guest is not that far yet (adb error, zygote not running): the boot wait asks again at its next
// poll. Everything else is done, also a failure or a boot that completed meanwhile: afterBoot's guest fix step then
// mounts what is still missing, after the boot as before. restarted: zygote was restarted here. mounted: the short
// names of the fixes mounted here.
//
// settings' ndk_direct_chain goes into the guest's properties right before the mount (guestfix.go): zygote reads
// the chainer's master switch when it starts, so it has to be set before this restart. With the fixes baked into the
// overlay (guestbake.go) there is no restart; the baked init script sets the switch before the first zygote, but in the
// boot where the list starts naming a game (the script is not baked yet) this function turned it on itself, and then
// restarts zygote once on its own (chainRestart); a boot that has completed by then goes without it until the next.
func (m *Manager) earlyGuestFixes(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, prog *progressor) (done,
	restarted bool, mounted []string) {
	i := inst.Index
	profiles, err := m.guestLibFixes(inst, settings)
	if err != nil {
		return true, false, nil // afterBoot's step says why
	}
	if len(profiles) == 0 {
		return true, false, nil // this image has no libfix.sh patch (API 37: guestfix.go)
	}
	state, ok := guestfix.EarlyBootState(m.shell(ctx, i, guestfix.EarlyBootProbe, statusAdbTimeout))
	switch {
	case !ok:
		return false, false, nil
	case state.Booted:
		return true, false, nil
	case !state.Zygote:
		return false, false, nil
	}
	remote, ok := m.pushGuestScript(ctx, i, guest.LibFix)
	if !ok {
		return true, false, nil
	}
	chainBefore := m.setDirectChain(ctx, inst, settings)
	prog.emit("vulkan_fix", fmt.Sprintf("实例 %d 开机过程中挂客体库补丁（Vulkan 驱动、ARM 转译层、图形库）", i), 0)
	g := m.guestIO(ctx, i)
	restarted, _, mounted = m.mountGuestFixes(ctx, i, guestFixIO{
		guestIO: g,
		remote:  remote,
		image:   guestfix.BakeImageID(inst.Dir),
		library: func(p guestpatch.Profile) string { return m.patchedGuestLibrary(ctx, i, p) },
		waitBack: func(uiBefore string) bool {
			// The boot may have completed right before the restart: sys.boot_completed then stays 1 while the
			// framework comes back, and the boot wait would go on at once. Otherwise it waits for the restarted one.
			if m.bootCompleted(ctx, i, statusAdbTimeout, false) {
				return m.waitFrameworkBack(ctx, g, uiBefore, frameworkBackTimeout)
			}
			return true
		},
		early: true,
	}, profiles, false, time.Time{})
	if !restarted && chainRestart(chainBefore, settings.NDKDirectChain) && !m.bootCompleted(ctx, i, statusAdbTimeout, false) {
		if r := m.su(ctx, i, "setprop ctl.restart zygote", 0); r.Code == 0 {
			m.Log.Infof("实例 %d 转译层直接链接的总开关这次开机才打开，重启一次 zygote 让它生效（之后的开机由覆盖层里的开机脚本在 zygote 之前打开）", i)
			restarted = true
		}
	}
	return true, restarted, mounted
}

// chainRestart: setDirectChain (before is what it found) turned direct chaining's master switch on in a running zygote,
// for a list that has a target: that zygote does not have the chainer, a restarted one will.
func chainRestart(before directChainState, chain []string) bool {
	target, _, _ := directChainTargets(chain)
	return target != "" && !before.on && before.zygote != ""
}

// guestFixIO is what mountGuestFixes works through: the instance's adb in Manager, a fake guest in tests.
type guestFixIO struct {
	guestIO
	remote   string                            // libfix.sh in the guest (pushed already)
	image    string                            // the base images' id for libfix.sh (bakeImageID); "" none
	library  func(p guestpatch.Profile) string // the host's patched copy (patchedGuestLibrary); "" when it cannot be had
	waitBack func(uiBefore string) bool        // after the zygote restart (waitFrameworkBack)
	early    bool                              // during the boot (earlyGuestFixes): the messages say so
}

func (m *Manager) logReport(r guestfix.Report) {
	if r.Warn {
		m.Log.Warnf("%s", r.Msg)
	} else {
		m.Log.Infof("%s", r.Msg)
	}
}

// owedMountGate is passed right before each libfix.sh run that may mount an owed fix (and so restart zygote, which
// ends every app and breaks an install that is running):
//   - the guest lock (guestLockPath), which InstallAPK holds while it installs: taken with TryLock, never waited
//     for (an install of a 3 GB game takes minutes, a start should not);
//   - then the foreground rule (guestfix.MountAllowed), read again at every call: the patched library may have taken
//     tens of seconds to make and upload since the last one, and a game may have been launched meanwhile.
//
// ok: both allow it, and release frees the lock right after that run returns: the restart has been triggered by
// then, and an install started after it only meets a framework that is coming back (what InstallAPK's own boot check
// and adb's errors report). Otherwise b says what is in the way and nothing is held.
func (m *Manager) owedMountGate(i int, g guestIO) (release func(), b guestfix.MountBlocker, ok bool) {
	l, free, err := host.TryLock(m.guestLockPath(i))
	if err != nil || !free {
		return nil, guestfix.InstallBlocker(err), false
	}
	probe := g.shell(guestfix.ForegroundProbeScript, 0)
	allowed, front := guestfix.MountAllowed(probe.Out)
	if !allowed {
		l.Unlock()
		m.Log.Debugf("实例 %d 前台检查: %s", i, orText(tail(joinNonEmptyLines(probe.Out, " | "), 300), "无输出"))
		return nil, guestfix.ForegroundBlocker(front), false
	}
	m.Log.Infof("实例 %d 这次开机的客体库补丁还没做，前台是 %s、没有应用在用，也没有安装在进行，接着挂（会重启 zygote）",
		i, front)
	return l.Unlock, guestfix.MountBlocker{}, true
}

// mountGuestFixes is the mounting part of ensureGuestFixes (a launched boot, or an owed one, owed=true: every run
// that may mount passes owedMountGate first; until is the marker's deadline for the messages). Returns whether zygote
// was restarted, whether an owed fix is still owed (deferred while the guest is in use), and the short names of the
// fixes mounted in this run.
func (m *Manager) mountGuestFixes(ctx context.Context, i int, fx guestFixIO, profiles []guestpatch.Profile, owed bool,
	until time.Time) (restarted, pending bool, mounted []string) {
	// gatedFix is one libfix.sh run over ps, for an owed fix only once owedMountGate allows it, with the guest lock
	// held over the run. ok=false: deferred (logged here) and nothing ran.
	gatedFix := func(ps []guestpatch.Profile, first bool) (out string, ok, pending bool) {
		var release func()
		var b guestfix.MountBlocker
		allowed := false
		if owed {
			release, b, allowed = m.owedMountGate(i, fx.guestIO)
		} else {
			// A launched boot has no app of ours in front yet, but an install_apk of another modavd process may already
			// run (sys.boot_completed is 1 by now): the guest lock alone decides, the same way.
			l, free, err := host.TryLock(m.guestLockPath(i))
			if err == nil && free {
				release, allowed = l.Unlock, true
			} else {
				b = guestfix.InstallBlocker(err)
			}
		}
		if allowed {
			defer release()
			return fx.shell(guestfix.MountCommand(fx.remote, fx.image, ps), guestFixScriptTimeout).Out, true, false
		}
		if !first {
			// the first run said NEED_UPLOAD and mounted nothing: ps all want mounting. The uploads stay in the guest,
			// so the start that mounts them does not upload again (libfix.sh takes them into its cache).
			m.Log.Warnf("%s", guestfix.DeferredMessage(i, ps, b, b.Detail, until, time.Now()))
			return "", false, true
		}
		res := fx.shell(guestfix.CheckScript(ps), 0)
		pending, reports := guestfix.DeferredReport(i, res.Out, b, until, time.Now(), ps)
		for _, r := range reports {
			m.logReport(r)
		}
		return "", false, pending
	}

	uiBefore := strings.TrimSpace(fx.shell("pidof com.android.systemui", 0).Out)
	out, ok, pending := gatedFix(profiles, true)
	if !ok {
		return false, pending, nil
	}
	m.Log.Infof("实例 %d 客体库补丁 第 1 步（客体检查）: %s", i, orText(joinNonEmptyLines(out, "；"), "无输出"))
	status := guestfix.Status(out, profiles)
	uploadFailed := map[string]bool{}
	var next []guestpatch.Profile // a second run: the libraries ready and the ones uploaded now
	needUpload := false
	for _, p := range profiles {
		switch kind, _ := guestfix.Kind(status[p.GuestPath]); kind {
		case "READY":
			next = append(next, p)
		case "NEED_UPLOAD":
			needUpload = true
			if m.uploadGuestFix(i, fx, p) {
				next = append(next, p)
			} else {
				uploadFailed[p.GuestPath] = true
			}
		}
	}
	m.unbakeStale(i, fx, profiles, out, uploadFailed)
	if needUpload {
		if len(next) == 0 {
			return false, false, nil
		}
		if out, ok, pending = gatedFix(next, false); !ok {
			return false, pending, nil
		}
		m.Log.Infof("实例 %d 客体库补丁 第 3 步（挂载）: %s", i, orText(joinNonEmptyLines(out, "；"), "无输出"))
		second := guestfix.Status(out, next)
		for _, p := range next {
			if s, ok := second[p.GuestPath]; ok {
				status[p.GuestPath] = s
			} else {
				delete(status, p.GuestPath) // no line this time: reported as such below
			}
		}
	}

	var names []string // for the log: the patches' full names
	var short []string // for the caller: what the boot summary names them by
	for _, p := range profiles {
		if uploadFailed[p.GuestPath] {
			continue // warned already
		}
		r, ok := guestfix.Result(i, p, status[p.GuestPath], out)
		m.logReport(r)
		if ok {
			names = append(names, p.Name)
			short = append(short, p.Short)
		}
	}
	if lastNonEmptyLine(out) != "RESTARTED" {
		return false, false, short
	}

	started := time.Now()
	back := fx.waitBack(uiBefore)
	if ctx.Err() != nil {
		return true, false, short // canceled while waiting: zygote did restart, but nothing is known about the framework
	}
	if fx.early && back {
		m.Log.Infof("实例 %d 客体库补丁已在开机过程中挂上（%s），zygote 已重启，接着等安卓开机完成", i,
			strings.Join(names, "、"))
		return true, false, short
	}
	how := "超时未回来"
	if back {
		how = "已回来"
	}
	m.Log.Infof("实例 %d 客体库补丁已挂上（%s），zygote 重启后系统界面%s（%.0f 秒）", i, strings.Join(names, "、"), how,
		time.Since(started).Seconds())
	return true, false, short
}

// uploadGuestFix pushes the host's patched copy of p to p.UploadPath (patchedGuestLibrary makes it when needed).
// false: it could not be had or pushed (logged).
func (m *Manager) uploadGuestFix(i int, fx guestFixIO, p guestpatch.Profile) bool {
	library := fx.library(p)
	if library == "" {
		return false
	}
	res := fx.adb(60*time.Second, "push", library, p.UploadPath)
	if res.Code != 0 {
		m.Log.Warnf("实例 %d %s没挂: 推送补丁库失败: %s", i, p.Name, tail(res.Out, 200))
		return false
	}
	m.Log.Infof("实例 %d %s 第 2 步: 已推送 %s（sha256 %s）到 %s", i, p.Name, library, p.FixSHA256, p.UploadPath)
	return true
}

// patchedGuestLibrary is the host cache <root>\guest-patches\<p.CacheName>, made when missing or bad: pull the
// guest's own library, check its hash, patch, check the result's hash (p.Patch), write it. "" when any step fails
// (logged, nothing mounted). Host I/O errors (disk full, a virus scanner holding the file) are warnings too.
//
// Two instances (separate modavd processes) may build it at once: each writes its own temp file and renames it
// over the cache; one that cannot rename takes the other's file when that has the right hash.
func (m *Manager) patchedGuestLibrary(ctx context.Context, i int, p guestpatch.Profile) string {
	dir := m.Root.GuestPatchDir()
	library := filepath.Join(dir, p.CacheName)
	ioFail := func(err error) string {
		m.Log.Warnf("实例 %d %s没挂: 本机读写补丁库失败（%s）: %v", i, p.Name, library, err)
		return ""
	}

	if data, err := os.ReadFile(library); err == nil {
		digest := guestpatch.SHA256Hex(data)
		if digest == p.FixSHA256 {
			m.Log.Infof("实例 %d %s: 用本机缓存 %s", i, p.Name, library)
			return library
		}
		m.Log.Warnf("本机缓存的%s补丁版哈希不对（%s），重新生成: %s", p.Lib, digest, library)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return ioFail(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ioFail(err)
	}

	original := filepath.Join(dir, fmt.Sprintf("%s-%d.orig.so", strings.TrimSuffix(path.Base(p.GuestPath), ".so"), i))
	defer os.Remove(original)
	res := m.ADB.Run(ctx, adb.RunOptions{Serial: m.Root.Ports().Serial(i), Timeout: 60 * time.Second, Reregister: true},
		"pull", p.GuestPath, original)
	if res.Code != 0 || !regularFile(original) {
		m.Log.Warnf("实例 %d %s没挂: 从客体拉 %s 失败: %s", i, p.Name, p.GuestPath, tail(res.Out, 200))
		return ""
	}
	data, err := os.ReadFile(original)
	if err != nil {
		return ioFail(err)
	}
	m.Log.Infof("实例 %d 从客体拉到%s原版（sha256 %s），本机生成补丁版", i, p.Lib, guestpatch.SHA256Hex(data))
	patched, err := p.Patch(data)
	if err != nil {
		m.Log.Warnf("实例 %d %s没挂: %v", i, p.Name, err)
		return ""
	}
	if err := writeFileReplace(library, patched, fmt.Sprintf("%d-%d", os.Getpid(), i)); err != nil {
		if b, rerr := os.ReadFile(library); rerr == nil && guestpatch.SHA256Hex(b) == p.FixSHA256 {
			// another start wrote the same file meanwhile (and may be pushing it right now)
			return library
		}
		return ioFail(err)
	}
	m.Log.Infof("实例 %d 已在本机生成%s补丁版（sha256 %s）: %s", i, p.Lib, p.FixSHA256, library)
	return library
}

// writeFileReplace writes path through <path>.<tag>.tmp and a rename over it, retried for up to 3 s while another
// process has the target open (an adb push reading it). The temp file is removed on failure.
func writeFileReplace(path string, data []byte, tag string) error {
	return contract.WriteFileReplace(path, data, tag)
}

// waitFrameworkBack waits after the zygote restart until SystemUI runs as a new process, then 8 s more (launcher).
func (m *Manager) waitFrameworkBack(ctx context.Context, g guestIO, uiBefore string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	if !sleepOrDone(ctx, 2*time.Second) {
		return false
	}
	for time.Now().Before(deadline) {
		res := g.shell("pidof com.android.systemui", 10*time.Second)
		// pidof exits 1 with no output while SystemUI is down; an adb error text is no new pid either
		if ui := strings.TrimSpace(res.Out); res.Code == 0 && ui != "" && ui != uiBefore {
			return sleepOrDone(ctx, 8*time.Second)
		}
		if !sleepOrDone(ctx, 2*time.Second) {
			return false
		}
	}
	return false
}
