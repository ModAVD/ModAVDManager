package emu

// The new engine's own after-boot setup (B5, ENGINE-DESIGN §3.3c).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// nextDebloatPackages is the new engine's manifest: the classic list (firstboot.go) plus the two Google apps the
// API 37 image carries that the API 34 one did not (Gemini, Personal Safety; read on a real instance, 12-14). The
// classic first boot keeps using debloatPackages alone; bumping nextDebloatVersion re-runs the step on instances
// whose record is older.
var nextDebloatPackages = slices.Concat(debloatPackages,
	[]string{"com.google.android.apps.bard", "com.google.android.apps.safetyhub"})

// nextDebloatVersionKey is the mas-avd.json instances.<i> key recording which version of the manifest an instance
// has been processed with; nextDebloatVersion is the current one.
const nextDebloatVersionKey = "nextDebloatVersion"

// nextDebloatVersion is the version of nextDebloatPackages instances are processed with: the first boot records it
// when the setup had no failure, and afterBootNextChecks runs the disable step again on an initialized instance
// whose record is missing or older. Bump it when the manifest changes.
const nextDebloatVersion = 1

// settingsPackage anchors the list-readiness check: a complete `pm list packages` always has it.
const settingsPackage = "com.android.settings"

// The debloat list wait and the retry pacing are variables, as the other boot waits in this package are
// (bootwatch.go, bootready.go): the tests shorten them.
var (
	// nextDebloatTimeout covers the installed list, all disable attempts and their verification together.
	nextDebloatTimeout = 120 * time.Second
	// nextDebloatListMinLines: a complete package list of the API 37 image is about 263 lines; a read with fewer
	// packages has not finished arriving even when pm exited 0.
	nextDebloatListMinLines = 200
	// nextDebloatListInterval is the gap between two package-list reads.
	nextDebloatListInterval = 2 * time.Second
	// nextDebloatListTimeout is the whole wait for a complete package list; a boot that gets none records the
	// failure and tries again next boot.
	nextDebloatListTimeout = 60 * time.Second
	// nextDebloatMaxRounds is how many passes the disable step gets: the first disables everything the image has,
	// the others retry what the verification read found still enabled.
	nextDebloatMaxRounds = 3
)

// afterBootNext first checks KernelSU on rooted Play images and can request
// a restart before setup. It checks the host IME on every completed boot.
// On the first boot it disables
// Bluetooth (its stack otherwise keeps a core busy), disables the preinstalled
// apps the image has, installs the list launcher, records the renderer, locks
// the orientation and applies a pending language/time zone, then records the
// instance as initialized. Later boots check the launcher, reapply the
// orientation policy, finish a pending language/time zone and catch up the
// preinstalled-app manifest (nextDebloatCatchUp). The caller handles
// launch prefetch and automatic trim after this setup succeeds.
func (m *Manager) afterBootNext(ctx context.Context, inst *avd.Instance, mode bootSetup, orientation, logPath string, prog *progressor, rooted bool, opts guestpatch.Options, settings instsettings.Settings) (afterBootResult, error) {
	var r afterBootResult
	trace := bootTiming(ctx)
	i := inst.Index
	appRoot := settings.NextAppRoot
	// A value next_app_root does not take is dropped to auto (off), but that fallback is no choice: acting on it
	// could revoke grants and restart an instance the person authorized.
	appRootInvalid := settings.Invalid(instsettings.KeyNextAppRoot)
	p, running, err := afterBootFindQemu(m, i)
	if err != nil {
		return r, err
	}
	if m.bootStopped(i, p) {
		return r, errBootStopped
	}
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	needConsoleFallback := rooted
	if !rooted {
		if appRoot {
			m.Log.Warnf("给应用 root 需要 KernelSU，请将 next_kernelsu 改为 on 或 auto 并重新开机")
		} else if state, _ := readAppRoot(inst); state != "" && !appRootInvalid {
			m.Log.Warnf("待清除授权并重启，需带 KernelSU 开机")
		}
		m.Log.Infof("实例 %d 没带 root 底座，跳过 linker64 别名、语言设置、原生桌面移除、内核日志调节和应用启动预读", i)
	} else if inst.NextPlay() {
		ksu := trace.begin("kernel-su")
		boot, err := m.ensureNextKernelSU(ctx, inst, mode, prog, opts, settings.NextBalloon != "off")
		ksu.finish(err)
		if err != nil {
			if ctx.Err() != nil {
				return r, ctxErr(ctx)
			}
			if errs.CodeOf(err) == errs.NotReady {
				return r, err
			}
			return r, errs.Wrap(errs.LaunchFailed, err, "新引擎 KernelSU 初始化失败："+err.Error())
		}
		// Only a boot this start launched may be restarted for a KernelSU
		// or app root change: a take-over runs an instance somebody may be
		// using, so pending work stays recorded and is reported instead.
		// Installation can wait until the module is active.
		mayRestart := mode == setupLaunched
		restart := boot.restart
		r.bootTraceReason = boot.bootTraceReason
		switch {
		case !running:
			// Without the process there is no identity to record a
			// revocation under: leave the state alone.
			if state, _ := readAppRoot(inst); state != "" || appRoot {
				m.Log.Warnf("实例 %d 读不到模拟器进程，应用 root 设置这次不动", i)
			}
		case settings.Unreadable():
			m.Log.Warnf("实例 %d 的 %s 读不了，应用 root 设置这次不动", i, instsettings.FileName)
		case appRootInvalid:
			m.Log.Warnf("实例 %d 的 %s 里 next_app_root 键名或值有误，应用 root 设置这次不动；请在 [guest] 下写 true / false / auto", i, instsettings.FileName)
		case restart && appRoot:
		default:
			appRootTiming := trace.begin("app-root-sync")
			revoke, err := m.syncAppRoot(ctx, inst, p, appRoot, mayRestart)
			appRootTiming.finish(err)
			if err != nil {
				m.Log.Warnf("实例 %d 应用 root 设置尚未生效：%v", i, err)
				// Even an enabled switch may have a pending revocation.
				var installErr *appRootInstallError
				if !errors.As(err, &installErr) {
					return r, err
				}
			}
			if revoke && r.bootTraceReason == "" {
				r.bootTraceReason = "app-root-change"
			}
			restart = restart || revoke
		}
		if restart {
			r.nextRestart = true
			return r, nil
		}
		needConsoleFallback = !boot.consoleQuiet
		r.nextServices = boot.services
	}
	// The Play module normally binds before zygote. A pending module
	// update may still need the namespace mount.
	// EnsureLinkerAlias logs a failure and the boot goes on without it. An
	// unconfirmed mount is not proof that the alias is in effect: the result
	// carries it to the start's own interception, which does not report the
	// instance as ready (start.go).
	linkerUnknown := false
	if rooted {
		alias := trace.begin("linker-alias")
		linkerUnknown = m.EnsureLinkerAlias(ctx, inst) == linkerAliasUnknown
		if linkerUnknown {
			alias.end("unconfirmed")
		} else {
			alias.end("returned")
		}
	}
	r.LinkerAliasUnknown = linkerUnknown
	if linkerUnknown {
		m.Log.Warnf("ModAVD 实例 %d linker64 符号名补丁挂没挂上不确定，这次开机按未确认处理；再运行一次 start 会重新核对", i)
	}
	if m.initialized(i) {
		m.afterBootNextChecks(ctx, inst, mode, orientation, rooted)
		return m.afterBootNextHostIme(ctx, i, prog, r, needConsoleFallback)
	}
	prog.needReady()
	prog.emit("first_boot", fmt.Sprintf("实例 %d：新引擎首次开机，关蓝牙", i), progressFirstBoot)
	m.Log.Infof("ModAVD 实例 %d 首次开机，正在初始化（新引擎）", i)
	var failures []string
	if linkerUnknown {
		// Not written as a finished setup: the next start checks the mount again.
		failures = append(failures, "linker64 符号名补丁挂没挂上不确定（再运行一次 start 核对）")
	}
	bluetooth := trace.begin("bluetooth-disable")
	if res := m.shell(ctx, i, "svc bluetooth disable", 0); res.Code != 0 {
		bluetooth.end("error")
		failures = append(failures, "关闭蓝牙: "+res.Out)
	} else {
		bluetooth.end("ok")
	}
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	// The user may have closed the window meanwhile: that is a normal shutdown, not a
	// failed initial setup to record.
	if m.bootWindowClosingFor(i, p) {
		return r, errBootClosing
	}
	// The rest of the first-boot setup, in the order the user sees it: apps gone,
	// launcher, renderer, orientation, language/time zone. A failed one is kept in
	// initErrors for the next boot and never stops this one.
	debloat := trace.begin("first-boot-debloat")
	if f := m.disableNextDebloat(ctx, i); f != "" {
		debloat.end("error")
		failures = append(failures, f)
	} else {
		debloat.end("ok")
	}
	// A root without the launcher APK is no failure to record, as in classic firstBootInit (the record says
	// "pixel" and the next boot's ensure step tries again). An install that fails with the APK there is one.
	launcher := "pixel"
	if regularFile(m.Root.LauncherAPK()) {
		launch := trace.begin("launcher-install")
		launcher = m.installLauncherPackage(ctx, i, stockLauncherPackage(inst.Engine), rooted)
		if launcher != lightLauncherPackage {
			launch.end("error")
			failures = append(failures, "安装应用列表桌面失败（桌面仍是原生 Pixel）")
		} else {
			launch.end("ok")
		}
	}
	gpuMode := inst.Config.Value("hw.gpu.mode")
	renderTiming := trace.begin("renderer-check")
	renderer, software, rendererOK := m.rendererState(ctx, i, gpuMode)
	if rendererOK {
		renderTiming.end("observed")
	} else {
		renderTiming.end("unconfirmed")
	}
	// The setting is recorded only from a read that gave a renderer on a boot this process launched with it: a
	// taken-over qemu may run another setting, and an empty read is no detection at all. Without the record the next
	// launched boot reads again (recheckRenderer, ModAVD/ModAVD#612).
	recordedGpuMode := ""
	if rendererOK && mode == setupLaunched {
		recordedGpuMode = gpuMode
	}
	rotate := trace.begin("orientation")
	if err := m.setupOrientation(ctx, inst, orientation); err != nil {
		rotate.end("error")
		failures = append(failures, err.Error())
	} else {
		rotate.end("returned")
	}
	zone := trace.begin("time-zone")
	if err := m.applyZoneOnce(i, mode); err != nil {
		zone.end("error")
		failures = append(failures, fmt.Sprintf("实例 %d 没能记下时区已设置，下次开机再设一次: %v", i, err))
	} else {
		zone.end("returned")
	}
	if rooted {
		regional := trace.begin("language")
		if err := m.applyRegional(ctx, i, mode); err != nil {
			regional.end("error")
			failures = append(failures, fmt.Sprintf("实例 %d 语言设置未完成，下次继续: %v", i, err))
		} else {
			regional.end("returned")
		}
	}
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	if m.bootWindowClosingFor(i, p) {
		return r, errBootClosing
	}
	if err := m.writeInitMeta(i, len(failures) == 0, launcher, renderer, software, recordedGpuMode, failures); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 初始化结果没写进 mas-avd.json，下次开机重做: %v", i, err)
	}
	if len(failures) == 0 {
		// The debloat manifest version is recorded only with a setup that had no failure: a failed step keeps
		// initialized=false and the next boot redoes the first boot, the debloat included.
		m.recordNextDebloatVersion(i)
	}
	r.FirstBoot = true
	if len(failures) > 0 {
		m.Log.Warnf("ModAVD 实例 %d 初始化有失败项，下次开机重试: %s", i, pyList(failures))
	} else {
		m.Log.Infof("ModAVD 实例 %d 初始化完成（新引擎，日志 %s）", i, logPath)
	}
	return m.afterBootNextHostIme(ctx, i, prog, r, needConsoleFallback)
}

// nextKernelConsoleQuiet lowers the guest console log level to 3 once Android is up: the engine runs with
// -show-kernel (launch_next.go), so everything the console prints lands in the emulator log. Up to here that is
// the boot, which is what a guest dying before adb leaves; after it the API 37 image keeps printing (servicemanager
// asks for a UWB service about once a second, about 0.8 KB/s, measured 12-15). Level 3 keeps only critical and
// worse (a panic, an oops) and stopped the growth on a real instance.
// nextKernelConsoleTimeout bounds quietNextKernelConsole (the command returns at once on a booted guest).
var nextKernelConsoleTimeout = 5 * time.Second

const nextKernelConsoleQuiet = "su 0 sh -c '" + nextPrintkWrite + "'"

// Fall back for a staged module update, a missing or late hook, or an unreadable
// level. As before, this is optional and bounded, after the required setup.
func (m *Manager) quietNextKernelConsole(ctx context.Context, i int) {
	if res := m.shell(ctx, i, nextKernelConsoleQuiet, nextKernelConsoleTimeout); res.Code != 0 {
		m.Log.Warnf("实例 %d 没能调低客体内核控制台的日志级别，模拟器日志会一直变大: %s", i, orText(tail(res.Out, 200), "无输出"))
	}
}

// afterBootNextHostIme runs the steps every completed boot needs, a take-over
// included, as on classic: the install-sources app op (7c, allowInstallSources)
// and the host IME check. Both are optional, so they run after the required
// setup and checks: a slow install can never use up a create's time budget
// before the first-boot record is written. The IME result describes the default
// keyboard only and never decides whether initialization succeeded; a
// cancellation is still passed on.
func (m *Manager) afterBootNextHostIme(ctx context.Context, i int, prog *progressor, r afterBootResult, needConsoleFallback bool) (afterBootResult, error) {
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	trace := bootTiming(ctx)
	if needConsoleFallback {
		trace.run("kernel-console-fallback", func() { m.quietNextKernelConsole(ctx, i) })
	}
	m.allowInstallSources(ctx, i)
	trace.run("host-ime", func() { r.HostIME = m.setupNextHostIme(ctx, i, prog) })
	prog.readyStep(readyStepTune)
	return r, ctxErr(ctx)
}

// afterBootNextChecks runs on every boot of an initialized next instance. The
// launcher check is how an instance initialized before the new engine had a
// launcher catches up; the orientation policy and a pending language or time
// zone are applied as on classic. The debloat catch-up (nextDebloatCatchUp)
// runs only on a fresh boot; the renderer re-read of recheckRenderer
// (ModAVD/ModAVD#612) runs only on a boot this start launched, never on a
// taken-over qemu (a guest reboot inside it included). Even an interrupted
// setup can have a user app in front when a later start takes over.
func (m *Manager) afterBootNextChecks(ctx context.Context, inst *avd.Instance, mode bootSetup, orientation string, rooted bool) {
	i := inst.Index
	trace := bootTiming(ctx)
	trace.run("launcher-check", func() { m.ensureNextLauncher(ctx, inst, mode, rooted) })
	if mode == setupLaunched {
		trace.run("renderer-recheck", func() { m.recheckRenderer(ctx, inst) })
	}
	if mode != setupAdopted {
		rotate := trace.begin("orientation")
		if err := m.setupOrientation(ctx, inst, orientation); err != nil {
			rotate.end("error")
			m.Log.Warnf("%s", err.Error())
		} else {
			rotate.end("returned")
		}
	}
	zone := trace.begin("time-zone")
	if err := m.applyZoneOnce(i, mode); err != nil {
		zone.end("error")
		m.Log.Warnf("实例 %d 没能记下时区已设置，下次开机再设一次: %v", i, err)
	} else {
		zone.end("returned")
	}
	if rooted {
		regional := trace.begin("language")
		if err := m.applyRegional(ctx, i, mode); err != nil {
			regional.end("error")
			m.Log.Warnf("实例 %d 语言设置未完成，下次继续: %v", i, err)
		} else {
			regional.end("returned")
		}
	}
	if mode == setupLaunched || mode == setupNextRebooted {
		trace.run("debloat-catch-up", func() { m.nextDebloatCatchUp(ctx, i) })
	}
}

// recheckRenderer re-reads the renderer when this boot runs with a render setting the record was not made with
// (ModAVD/ModAVD#612): the first boot detects the renderer once, so an instance whose config.ini hw.gpu.mode changed
// since would keep showing the old one. Only a boot this call launched (setupLaunched): an adopted or owed qemu may
// predate the setting's change, and the renderer it shows belongs to the setting it was launched with. A record
// without a render setting (an instance initialized before it was recorded, or a first boot whose read failed) is
// read again too. The record is left alone when the read gives no renderer: the next boot tries again.
func (m *Manager) recheckRenderer(ctx context.Context, inst *avd.Instance) {
	i := inst.Index
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return
	}
	mode := inst.Config.Value("hw.gpu.mode")
	if v := meta.Get("gpuMode"); v != nil {
		if recorded, _ := v.Str(); sameRenderSetting(recorded, mode) {
			return
		}
	}
	renderer, software, ok := m.rendererState(ctx, i, mode)
	if !ok {
		return
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
		"renderer":         jsonord.NewString(renderer),
		"softwareRenderer": jsonord.NewBool(software),
		"gpuMode":          jsonord.NewString(mode),
	}); err != nil {
		m.Log.Warnf("实例 %d 渲染设置变了，重新检测的渲染器没写进 mas-avd.json: %v", i, err)
		return
	}
	m.Log.Infof("实例 %d 渲染设置已改为 %s，渲染器重新检测为：%s", i, mode, renderer)
}

// sameRenderSetting: two hw.gpu.mode values are the same render setting (surrounding space and case do not matter).
func sameRenderSetting(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// disableNextDebloat disables the preinstalled apps of nextDebloatPackages that this image actually has (a package
// the list has but the image does not is skipped, not an error). One `pm disable-user` command per package: a
// chained command's exit code is only the last one's, so a failure earlier in the chain went unreported. The
// installed list is waited for until complete (waitNextDebloatList); a short read is never taken as "nothing to
// disable". After the passes, a verification read of the disabled list decides what is still enabled: what is
// missing is retried on its own for up to nextDebloatMaxRounds rounds, and what is left is returned as a failure
// (initErrors on the first boot, a warning on the catch-up) with the packages' names and the tail of their last
// command output. "" means every package the image has is disabled.
func (m *Manager) disableNextDebloat(ctx context.Context, i int) string {
	ctx, cancel := context.WithTimeout(ctx, nextDebloatTimeout)
	defer cancel()
	installed, fail := m.waitNextDebloatList(ctx, i)
	if fail != "" {
		return fail
	}
	var targets []string
	for _, pkg := range nextDebloatPackages {
		if installed[pkg] {
			targets = append(targets, pkg)
		}
	}
	m.Log.Infof("实例 %d 预装应用列表读到 %d 个包，清单命中 %d 个", i, len(installed), len(targets))
	if ctx.Err() != nil {
		return nextDebloatInterrupted(ctx, targets)
	}
	if len(targets) == 0 {
		return ""
	}
	// Already-disabled packages are not touched again: the catch-up of an instance initialized by an older
	// version meets them here.
	disabled := m.nextDebloatDisabledSet(ctx, i)
	if ctx.Err() != nil {
		return nextDebloatInterrupted(ctx, targets)
	}
	pending := nextDebloatMissing(targets, disabled)
	already := len(targets) - len(pending)
	lastOut := map[string]string{}
	for round := 1; round <= nextDebloatMaxRounds && len(pending) > 0; round++ {
		for _, pkg := range pending {
			res := m.shell(ctx, i, "pm disable-user --user 0 "+pkg, 0)
			if ctx.Err() != nil {
				return nextDebloatInterrupted(ctx, pending)
			}
			lastOut[pkg] = res.Out
		}
		// The verification read is what decides, not the command's own answer: a command can exit 0 and print
		// disabled-user without the package being off.
		disabled = m.nextDebloatDisabledSet(ctx, i)
		if ctx.Err() != nil {
			return nextDebloatInterrupted(ctx, pending)
		}
		pending = nextDebloatMissing(pending, disabled)
	}
	m.Log.Infof("实例 %d 预装应用停用了 %d 个，%d 个已是停用", i, len(targets)-already-len(pending), already)
	if len(pending) == 0 {
		return ""
	}
	var parts []string
	for _, pkg := range pending {
		parts = append(parts, pkg+"（"+orText(tail(lastOut[pkg], 200), "无输出")+"）")
	}
	m.Log.Warnf("实例 %d 预装应用没停用: %s", i, strings.Join(pending, ", "))
	return "禁用预装应用失败: " + strings.Join(parts, ", ")
}

// Only the last completed verification can tell which packages are off.
func nextDebloatInterrupted(ctx context.Context, pending []string) string {
	if ctx.Err() == context.Canceled {
		return "已取消"
	}
	return "停用预装应用超时，尚未确认停用的包: " + strings.Join(pending, ", ")
}

// waitNextDebloatList reads `pm list packages --user 0` until the list is ready: a read counts when it exits 0,
// lists at least nextDebloatListMinLines packages, has the Settings package and matches the previous read's set
// (two reads nextDebloatListInterval apart, at most nextDebloatListTimeout in total). Right after boot pm can
// answer with a short or empty list while exiting 0, so a list that never gets there is a failure, never "nothing
// to disable".
func (m *Manager) waitNextDebloatList(ctx context.Context, i int) (map[string]bool, string) {
	ctx, cancel := context.WithTimeout(ctx, nextDebloatListTimeout)
	defer cancel()
	var prev map[string]bool
	var last string
	for ctx.Err() == nil {
		res := m.shell(ctx, i, "pm list packages --user 0", 0)
		if ctx.Err() != nil {
			break
		}
		if res.Code == 0 {
			set := nextDebloatPackageSet(res.Out)
			if nextDebloatListReady(set, prev) {
				return set, ""
			}
			prev = set
		}
		last = res.Out
		if !sleepOrDone(ctx, nextDebloatListInterval) {
			break
		}
	}
	if ctx.Err() == context.Canceled {
		return nil, "已取消"
	}
	return nil, "预装应用列表没就绪（读取超时）: " + orText(tail(last, 200), "无输出")
}

// nextDebloatPackageSet parses `pm list packages` output into the set of its "package:<name>" lines.
func nextDebloatPackageSet(out string) map[string]bool {
	set := map[string]bool{}
	for _, line := range outputLines(out) {
		if pkg, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"); ok {
			set[pkg] = true
		}
	}
	return set
}

// nextDebloatListReady is the readiness rule of waitNextDebloatList: enough packages for the list to be the whole
// image's, the Settings package in it, and the previous read's set the same (the list has stopped changing). prev
// is nil before the first read.
func nextDebloatListReady(set, prev map[string]bool) bool {
	if len(set) < nextDebloatListMinLines || !set[settingsPackage] {
		return false
	}
	if prev == nil || len(set) != len(prev) {
		return false
	}
	for pkg := range set {
		if !prev[pkg] {
			return false
		}
	}
	return true
}

// nextDebloatMissing lists the packages of targets that disabled does not have, in targets' order.
func nextDebloatMissing(targets []string, disabled map[string]bool) []string {
	var missing []string
	for _, pkg := range targets {
		if !disabled[pkg] {
			missing = append(missing, pkg)
		}
	}
	return missing
}

// nextDebloatDisabledSet reads the disabled list (`pm list packages -d --user 0`). A read that fails gives the
// empty set: the disable commands are idempotent, and the verification read after them decides what is still off.
func (m *Manager) nextDebloatDisabledSet(ctx context.Context, i int) map[string]bool {
	res := m.shell(ctx, i, "pm list packages -d --user 0", 0)
	if res.Code != 0 {
		return map[string]bool{}
	}
	return nextDebloatPackageSet(res.Out)
}

// recordNextDebloatVersion writes which manifest version this instance has been processed with.
func (m *Manager) recordNextDebloatVersion(i int) {
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(nextDebloatVersionKey, jsonord.NewInt(nextDebloatVersion))
		return nil
	}); err != nil {
		m.Log.Warnf("实例 %d 预装应用停用做完了，但处理记录没更新: %v", i, err)
	}
}

// nextDebloatCatchUp runs the disable step on the later boots of an initialized instance whose record is missing
// or older than nextDebloatVersion (an instance initialized before the manifest grew, or before the record
// existed). It runs the disable step and nothing else: the launcher, orientation and language/time-zone checks
// are the caller's own. A failed run is only logged and the record is left alone, so the next boot tries again.
func (m *Manager) nextDebloatCatchUp(ctx context.Context, i int) {
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return
	}
	if v, ok := meta.Get(nextDebloatVersionKey).Int(); ok && v >= nextDebloatVersion {
		return
	}
	if f := m.disableNextDebloat(ctx, i); f != "" {
		m.Log.Warnf("实例 %d 预装应用停用补做没做完，下次开机再试: %s", i, f)
		return
	}
	m.recordNextDebloatVersion(i)
}

// ensureNextLauncher runs on later boots of an initialized instance. An old
// preview instance has no launcher record (the first new-engine setup installed
// none): it gets the list launcher here, the way classic ensureListLauncher
// finishes a known old launcher's migration. A user's own HOME recorded as
// something else is left alone; so is a "pixel" record (a first boot without
// the launcher APK) once the actual HOME is not the stock launcher. Only a launched boot, as in classic: an adopted
// one may have a user app in front.
func (m *Manager) ensureNextLauncher(ctx context.Context, inst *avd.Instance, mode bootSetup, rooted bool) {
	if mode != setupLaunched {
		return
	}
	i := inst.Index
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return
	}
	g := m.guestIO(ctx, i)
	previous, _ := meta.Get("launcher").Str()
	switch previous {
	case lightLauncherPackage:
		if code, _ := meta.Get("launcherVersionCode").Int(); regularFile(m.Root.LauncherAPK()) && code < root.LauncherVersionCode {
			if m.updateListLauncher(i, g) {
				m.recordNextLauncher(i)
			}
		}
	case "", "pixel", legacyLauncherPackage:
		// The record is what we installed, not what is HOME now: an old preview
		// instance has none at all, and the user may have chosen a launcher since.
		// A first boot without the launcher APK records "pixel" and the user may
		// have chosen one after that too. An empty or "pixel" record migrates only
		// while the actual HOME is the stock launcher; a chosen or unreadable HOME
		// is kept, as classic ensureListLauncher reads HOME before migrating.
		if (previous == "" || previous == "pixel") && !isDefaultHome(g, stockLauncherPackage(inst.Engine)) {
			return
		}
		if !regularFile(m.Root.LauncherAPK()) || !m.installListAPK(i, g) || !m.setListHome(i, g) {
			return
		}
		if rooted {
			ok, saved, out := m.removeLauncherPackage(ctx, i, stockLauncherPackage(inst.Engine))
			m.logReport(pixelLauncherRemoveReport(i, "卸载原生 Pixel 桌面", ok, saved, out))
		}
		m.showListHome(i, g)
		m.recordNextLauncher(i)
		m.Log.Infof("实例 %d 桌面已换成应用列表", i)
	default:
		return
	}
	if rooted {
		m.ensureStockLauncherRemoved(ctx, i, stockLauncherPackage(inst.Engine))
	}
}

// recordNextLauncher writes what the launcher step installed, so the next boot
// checks it instead of installing it again.
func (m *Manager) recordNextLauncher(i int) {
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set("launcher", jsonord.NewString(lightLauncherPackage))
		meta.Set("launcherVersionCode", jsonord.NewInt(root.LauncherVersionCode))
		return nil
	}); err != nil {
		m.Log.Warnf("实例 %d 已切换应用列表桌面，但初始化记录没更新: %v", i, err)
	}
}
