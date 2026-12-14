package emu

// The new engine's after-boot setup (B5). Its first version does only what was
// verified on a real boot; every classic step is decided in the table of
// ENGINE-DESIGN §3.3b. The uncertain ones are left out on purpose.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// afterBootNext is afterBoot for the new engine: on the first boot it disables
// Bluetooth (its stack otherwise keeps a core busy), disables the preinstalled
// apps the image has, installs the list launcher, records the renderer, locks
// the orientation and applies a pending language/time zone, then records the
// instance as initialized. Later boots check the launcher, reapply the
// orientation policy and finish a pending language/time zone. It never runs the
// classic steps: no guest library patches, execution bridge, Play Store,
// KernelSU, disk work, host input method or tuning.
func (m *Manager) afterBootNext(ctx context.Context, inst *avd.Instance, mode bootSetup, orientation, logPath string, prog *progressor) (afterBootResult, error) {
	var r afterBootResult
	i := inst.Index
	p, _, err := afterBootFindQemu(m, i)
	if err != nil {
		return r, err
	}
	if m.bootStopped(i, p) {
		return r, errBootStopped
	}
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	// Every boot mounts the linker64 symbol-name alias again: the mount does not
	// survive a reboot, so this is not part of the first-boot setup below.
	// EnsureLinkerAlias logs a failure and the boot goes on without it. An
	// unconfirmed mount is not proof that the alias is in effect: the result
	// carries it to the start's own interception, which does not report the
	// instance as ready (start.go).
	linkerUnknown := m.EnsureLinkerAlias(ctx, inst) == linkerAliasUnknown
	r.LinkerAliasUnknown = linkerUnknown
	if linkerUnknown {
		m.Log.Warnf("ModAVD 实例 %d linker64 符号名补丁挂没挂上不确定，这次开机按未确认处理；再运行一次 start 会重新核对", i)
	}
	if m.initialized(i) {
		m.afterBootNextChecks(ctx, inst, mode, orientation)
		return r, nil
	}
	prog.needReady()
	prog.emit("first_boot", fmt.Sprintf("实例 %d：新引擎首次开机，关蓝牙", i), progressFirstBoot)
	m.Log.Infof("ModAVD 实例 %d 首次开机，正在初始化（新引擎）", i)
	var failures []string
	if linkerUnknown {
		// Not written as a finished setup: the next start checks the mount again.
		failures = append(failures, "linker64 符号名补丁挂没挂上不确定（再运行一次 start 核对）")
	}
	if res := m.shell(ctx, i, "svc bluetooth disable", 0); res.Code != 0 {
		failures = append(failures, "关闭蓝牙: "+res.Out)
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
	if f := m.disableNextDebloat(ctx, i); f != "" {
		failures = append(failures, f)
	}
	// A root without the launcher APK is no failure to record, as in classic firstBootInit (the record says
	// "pixel" and the next boot's ensure step tries again). An install that fails with the APK there is one.
	launcher := "pixel"
	if regularFile(m.Root.LauncherAPK()) {
		launcher = m.installLauncherPackage(ctx, i, stockLauncherPackage(inst.Engine))
		if launcher != lightLauncherPackage {
			failures = append(failures, "安装应用列表桌面失败（桌面仍是原生 Pixel）")
		}
	}
	renderer, software := m.rendererState(ctx, i)
	if err := m.setupOrientation(ctx, inst, orientation); err != nil {
		failures = append(failures, err.Error())
	}
	if err := m.applyZoneOnce(i, mode); err != nil {
		failures = append(failures, fmt.Sprintf("实例 %d 没能记下时区已设置，下次开机再设一次: %v", i, err))
	}
	if err := m.applyRegional(ctx, i, mode); err != nil {
		failures = append(failures, fmt.Sprintf("实例 %d 语言设置未完成，下次继续: %v", i, err))
	}
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	if m.bootWindowClosingFor(i, p) {
		return r, errBootClosing
	}
	if err := m.writeInitMeta(i, len(failures) == 0, launcher, renderer, software, failures); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 初始化结果没写进 mas-avd.json，下次开机重做: %v", i, err)
	}
	r.FirstBoot = true
	prog.readyStep(readyStepTune)
	if len(failures) > 0 {
		m.Log.Warnf("ModAVD 实例 %d 初始化有失败项，下次开机重试: %s", i, pyList(failures))
	} else {
		m.Log.Infof("ModAVD 实例 %d 初始化完成（新引擎，日志 %s）", i, logPath)
	}
	return r, nil
}

// afterBootNextChecks runs on every boot of an initialized next instance. The
// launcher check is how an instance initialized before the new engine had a
// launcher catches up; the orientation policy and a pending language or time
// zone are applied as on classic. Failures are only logged: the instance is
// initialized.
func (m *Manager) afterBootNextChecks(ctx context.Context, inst *avd.Instance, mode bootSetup, orientation string) {
	i := inst.Index
	m.ensureNextLauncher(ctx, inst, mode)
	if mode != setupAdopted {
		if err := m.setupOrientation(ctx, inst, orientation); err != nil {
			m.Log.Warnf("%s", err.Error())
		}
	}
	if err := m.applyZoneOnce(i, mode); err != nil {
		m.Log.Warnf("实例 %d 没能记下时区已设置，下次开机再设一次: %v", i, err)
	}
	if err := m.applyRegional(ctx, i, mode); err != nil {
		m.Log.Warnf("实例 %d 语言设置未完成，下次继续: %v", i, err)
	}
}

// disableNextDebloat disables the preinstalled apps of debloatPackages that this
// image actually has (the list is the classic API 34 image's). The installed
// set is read once; a package that is not there is skipped, not an error. A
// failure is returned for initErrors.
func (m *Manager) disableNextDebloat(ctx context.Context, i int) string {
	res := m.shell(ctx, i, "pm list packages --user 0", 0)
	if res.Code != 0 {
		return "读预装应用列表: " + tail(res.Out, 200)
	}
	installed := map[string]bool{}
	for _, line := range outputLines(res.Out) {
		if pkg, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"); ok {
			installed[pkg] = true
		}
	}
	var disable []string
	for _, pkg := range debloatPackages {
		if installed[pkg] {
			disable = append(disable, "pm disable-user --user 0 "+pkg)
		}
	}
	if len(disable) == 0 {
		return ""
	}
	if res := m.shell(ctx, i, strings.Join(disable, " ; "), 120*time.Second); res.Code != 0 {
		return "禁用预装应用: " + tail(res.Out, 200)
	}
	return ""
}

// ensureNextLauncher runs on later boots of an initialized instance. An old
// preview instance has no launcher record (the first new-engine setup installed
// none): it gets the list launcher here, the way classic ensureListLauncher
// finishes a known old launcher's migration. A user's own HOME recorded as
// something else is left alone; so is a "pixel" record (a first boot without
// the launcher APK) once the actual HOME is not the stock launcher. Only a launched boot, as in classic: an adopted
// one may have a user app in front.
func (m *Manager) ensureNextLauncher(ctx context.Context, inst *avd.Instance, mode bootSetup) {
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
		ok, saved, out := m.removeLauncherPackage(ctx, i, stockLauncherPackage(inst.Engine))
		m.logReport(pixelLauncherRemoveReport(i, "卸载原生 Pixel 桌面", ok, saved, out))
		m.showListHome(i, g)
		m.recordNextLauncher(i)
		m.Log.Infof("实例 %d 桌面已换成应用列表", i)
	default:
		return
	}
	m.ensureStockLauncherRemoved(ctx, i, stockLauncherPackage(inst.Engine))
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
