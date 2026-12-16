package emu

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// The list-only HOME launcher shipped in <root>\components is a small MIT-licensed Android app. It shows every
// launchable app directly, so HOME and wake-up never pass through a second clock-only page.
const (
	lightLauncherPackage = root.LauncherPackage
	lightLauncherHome    = root.LauncherPackage + "/.MainActivity"
	// the stock launcher the light one replaces
	pixelLauncherPackage = "com.google.android.apps.nexuslauncher"
	// the µLauncher package used by instances created before the list-only launcher was shipped
	legacyLauncherPackage = root.LegacyLauncherPackage
)

// stockLauncherPackages is the stock launcher's package per engine image: the classic API 34 image and the new
// engine's API 37 one. Both ship Pixel Launcher as com.google.android.apps.nexuslauncher (the API 37 name was read
// on a new-engine instance, 12-14). The table is per engine so an image that renames it changes only its row and
// never the classic constant.
var stockLauncherPackages = map[engine.Kind]string{
	engine.Classic: pixelLauncherPackage,
	engine.Next:    "com.google.android.apps.nexuslauncher",
}

// stockLauncherPackage is the stock launcher of k's image.
func stockLauncherPackage(k engine.Kind) string {
	if p, ok := stockLauncherPackages[k]; ok {
		return p
	}
	return pixelLauncherPackage
}

// debloatPackages are disabled after the first boot (`pm disable-user --user 0`, `pm enable` undoes it): about
// 480 MB of guest RAM. Google services, WebView, Chrome, keyboards, the file picker, the installer, network and
// telephony stay (AUTO-MAS DEBLOAT_PACKAGES).
var debloatPackages = []string{
	"com.google.android.googlequicksearchbox",
	"com.google.android.youtube",
	"com.google.android.apps.youtube.music",
	"com.google.android.gm",
	"com.google.android.apps.messaging",
	"com.google.android.dialer",
	"com.google.android.contacts",
	"com.google.android.apps.photos",
	"com.google.android.apps.maps",
	"com.google.android.apps.docs",
	"com.google.android.calendar",
	"com.google.android.deskclock",
	"com.google.android.apps.wellbeing",
	"com.google.android.as",
	"com.google.android.as.oss",
	"com.google.android.projection.gearhead",
	"com.google.android.marvin.talkback",
	"com.google.android.apps.restore",
	"com.google.android.feedback",
	"com.google.android.printservice.recommendation",
	"com.google.android.markup",
}

// firstBootInit is the persistent setup after the first boot (AUTO-MAS _first_boot_init), recorded in mas-avd.json:
// Bluetooth off, no immersive-mode hint, phone apps disabled, the light launcher, the renderer. A failed item leaves
// initialized=false and the next boot tries again.
func (m *Manager) firstBootInit(ctx context.Context, i int) {
	m.Log.Infof("ModAVD 实例 %d 首次开机，正在初始化", i)
	var failures []string

	// Wi-Fi is not turned off here: every boot turns it on with the fastpath (setupNetwork)
	if res := m.shell(ctx, i, "svc bluetooth disable ; settings put secure immersive_mode_confirmations confirmed", 0); res.Code != 0 {
		failures = append(failures, "基础设置: "+res.Out)
	}
	disable := make([]string, len(debloatPackages))
	for k, p := range debloatPackages {
		disable[k] = "pm disable-user --user 0 " + p
	}
	if res := m.shell(ctx, i, strings.Join(disable, " ; "), 120*time.Second); res.Code != 0 {
		failures = append(failures, "禁用预装应用: "+tail(res.Out, 200))
	}

	launcher := m.installLauncher(ctx, i)

	// The classic engine never reads config.ini's hw.gpu.mode (only the new one does), so the detection is recorded
	// without a render setting: "" keeps the record as it was.
	renderer, software, _ := m.rendererState(ctx, i, "")
	if ctx.Err() != nil {
		// the commands above were cut short: do not record a half run, the next boot does it again
		return
	}

	if err := m.writeInitMeta(i, len(failures) == 0, launcher, renderer, software, "", failures); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 初始化结果没写进 mas-avd.json，下次开机重做: %v", i, err)
	}
	if len(failures) > 0 {
		m.Log.Warnf("ModAVD 实例 %d 初始化有失败项，下次开机重试: %s", i, pyList(failures))
	} else {
		m.Log.Infof("ModAVD 实例 %d 初始化完成（桌面: %s）", i, launcher)
	}
}

// rendererState reads the guest's GLES renderer and says whether it is a software implementation, and whether the
// read gave a renderer at all. Without a usable GPU driver the guest falls back to software (SwiftShader on the
// classic engine, lavapipe on the new one): the picture is right, but the title screen alone takes 6.6 cores. Record
// it and say so instead of putting up with it silently. mode is the render setting this boot runs with (config.ini
// hw.gpu.mode, "" where none is recorded): a boot that chose software itself is not told to update its driver.
func (m *Manager) rendererState(ctx context.Context, i int, mode string) (renderer string, software, ok bool) {
	res := m.shell(ctx, i, "dumpsys SurfaceFlinger | grep GLES", 0)
	if res.Code == 0 {
		renderer = glesRenderer(res.Out)
	}
	software = isSoftwareRenderer(renderer)
	ok = res.Code == 0 && renderer != ""
	if software {
		if softwareSetting(mode) {
			m.Log.Warnf("ModAVD 实例 %d 正在用软件渲染（%s）：渲染设置就是 software，游戏会占满 CPU", i, renderer)
		} else {
			m.Log.Warnf("ModAVD 实例 %d 正在用软件渲染（%s）：没有可用的显卡驱动，游戏会占满 CPU，请更新显卡驱动", i, renderer)
		}
	}
	return renderer, software, ok
}

// isSoftwareRenderer: the GLES renderer string names a software implementation: SwiftShader (the classic engine's
// fallback) or lavapipe / llvmpipe (the new engine's software Vulkan device, libvulkan_lvp.dll; the same
// "device type 4 = CPU" judgement vkprobe.go makes of a probe). Any other string is a hardware driver's own.
func isSoftwareRenderer(renderer string) bool {
	s := strings.ToLower(renderer)
	return strings.Contains(s, "swiftshader") || strings.Contains(s, "llvmpipe") || strings.Contains(s, "lavapipe")
}

// softwareSetting: the render setting is software (config.ini hw.gpu.mode; ModAVD/ModAVD#442 opened it for the new
// engine, which renders with lavapipe then).
func softwareSetting(mode string) bool {
	return strings.EqualFold(strings.TrimSpace(mode), "software")
}

// glesRenderer picks the "GLES: vendor, renderer, version" line (the first line of the output is the
// "------------RE GLES------------" header).
func glesRenderer(out string) string {
	for _, line := range outputLines(out) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "GLES:") {
			return line
		}
	}
	return ""
}

// writeInitMeta merges the first-boot result into instances.<i> like AUTO-MAS update_instance_meta: existing keys
// keep their place, new ones are appended in its keyword order. gpuMode is the render setting (config.ini
// hw.gpu.mode) the renderer detection was made with, recorded next to it so a later boot can tell whether it has to
// read the renderer again (ModAVD/ModAVD#612); "" records no such key (the classic engine has no render setting).
// A renderer read that gave nothing (renderer "") records nothing about the renderer: an empty reading is not a
// detection, and overwriting a good record with it would make the next boot skip its retry.
func (m *Manager) writeInitMeta(i int, ok bool, launcher, renderer string, software bool, gpuMode string, failures []string) error {
	return m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		errsList := make([]*jsonord.Value, len(failures))
		for k, f := range failures {
			errsList[k] = jsonord.NewString(f)
		}
		meta.Set("initialized", jsonord.NewBool(ok))
		meta.Set("initializedAt", jsonord.NewString(root.NowISO()))
		meta.Set("launcher", jsonord.NewString(launcher))
		if renderer != "" {
			meta.Set("renderer", jsonord.NewString(renderer))
			meta.Set("softwareRenderer", jsonord.NewBool(software))
			if gpuMode != "" {
				meta.Set("gpuMode", jsonord.NewString(gpuMode))
			}
		}
		meta.Set("initErrors", jsonord.NewArray(errsList...))
		if launcher == lightLauncherPackage {
			meta.Set("launcherVersionCode", jsonord.NewInt(root.LauncherVersionCode))
		}
		return nil
	})
}

// A resolver, a failed query or a malformed component is never consent to replace a user's HOME.
const resolveHome = "cmd package resolve-activity --brief --user 0 -a android.intent.action.MAIN -c android.intent.category.HOME"

func isDefaultHome(g guestIO, pkg string) bool {
	res := g.shell(resolveHome, 0)
	_, ok := parseLauncherComponent(pkg, res.Out)
	return res.Code == 0 && ok
}

func (m *Manager) installListAPK(i int, g guestIO) bool {
	res := g.adb(installLauncherTimeout, "install", "-r", m.Root.LauncherAPK())
	if res.Code != 0 || !strings.Contains(res.Out, "Success") {
		m.Log.Warnf("实例 %d 安装轻量桌面失败: %s", i, res.Out)
		return false
	}
	return true
}

func (m *Manager) setListHome(i int, g guestIO) bool {
	// Verify the switch before uninstalling any launcher or recording success.
	if res := g.shell("cmd package set-home-activity --user 0 "+lightLauncherHome, 0); res.Code != 0 || !isDefaultHome(g, lightLauncherPackage) {
		m.Log.Warnf("实例 %d 设置轻量桌面失败: %s", i, res.Out)
		return false
	}
	return true
}

func (m *Manager) showListHome(i int, g guestIO) {
	if res := g.shell("input keyevent KEYCODE_HOME", 0); res.Code != 0 {
		m.Log.Warnf("实例 %d 回到轻量桌面失败: %s", i, res.Out)
	}
}

// installLauncher sets up a new instance of the classic image. Only the stock launcher needs removing on a fresh
// image.
func (m *Manager) installLauncher(ctx context.Context, i int) string {
	return m.installLauncherPackage(ctx, i, pixelLauncherPackage, true)
}

// installLauncherPackage is installLauncher for an image whose stock launcher is stock (stockLauncherPackage).
func (m *Manager) installLauncherPackage(ctx context.Context, i int, stock string, rooted bool) string {
	g := m.guestIO(ctx, i)
	if !regularFile(m.Root.LauncherAPK()) || !m.installListAPK(i, g) || !m.setListHome(i, g) {
		return "pixel"
	}

	// The stock launcher is uninstalled for user 0 (the system partition keeps it; `cmd package install-existing`
	// restores it), not disabled: disabling sends PACKAGE_CHANGED, SystemUI's OverviewProxyService then looks for
	// the stock launcher's recents service and crashes on null, which breaks the home switch transition and leaves
	// only the wallpaper on the first boot. Uninstalling sends PACKAGE_REMOVED, which it ignores (10-08). The removal
	// is waited for until it is on disk (pixelLauncherRemoveScript); one that fails is retried at the next boot
	// (ensurePixelLauncherRemoved), the light launcher is home all the same.
	if rooted {
		ok, saved, out := m.removeLauncherPackage(ctx, i, stock)
		if r := pixelLauncherRemoveReport(i, "卸载原生 Pixel 桌面", ok, saved, out); r.warn {
			m.logReport(r)
		}
	}
	m.showListHome(i, g)
	return lightLauncherPackage
}

// Older managers did not record the version. Upgrade in place only while our launcher is still HOME.
// A newer or unreadable version, or a signer mismatch, must never lead to an uninstall.
func (m *Manager) updateListLauncher(i int, g guestIO) bool {
	res := g.shell("pm list packages --show-versioncode --user 0 "+lightLauncherPackage, 0)
	if res.Code != 0 {
		return false
	}
	for _, line := range outputLines(res.Out) {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"+lightLauncherPackage+" versionCode:")
		if !ok {
			continue
		}
		code, err := strconv.ParseUint(v, 10, 64)
		if err != nil || code == 0 || code > root.LauncherVersionCode {
			return false
		}
		return code == root.LauncherVersionCode || (isDefaultHome(g, lightLauncherPackage) && m.installListAPK(i, g))
	}
	return false
}

// migrateListHome can lose adb or the final metadata write after Android has changed HOME. Save the
// intent first so a later cold boot can finish our switch without claiming a user's manual selection.
func (m *Manager) migrateListHome(i int, g guestIO, previous, pending string) bool {
	res := g.shell(resolveHome, 0)
	if res.Code != 0 {
		return false
	}
	_, oldHome := parseLauncherComponent(previous, res.Out)
	if oldHome {
		if !m.installListAPK(i, g) {
			return false
		}
		if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
			"launcherMigrationFrom": jsonord.NewString(previous),
		}); err != nil {
			m.Log.Warnf("实例 %d 桌面迁移记录写入失败，保留原桌面: %v", i, err)
			return false
		}
		if !m.setListHome(i, g) {
			return false
		}
	} else {
		home := lastNonEmptyLine(res.Out)
		if pending != previous || (home != lightLauncherHome && home != lightLauncherPackage+"/"+lightLauncherPackage+".MainActivity") {
			return false
		}
		if !m.updateListLauncher(i, g) {
			return false
		}
	}
	// A previous attempt may already have removed µLauncher. Pixel has its own check after this step.
	if previous == legacyLauncherPackage {
		if !oldHome {
			listed := g.shell("pm list packages --user 0 "+legacyLauncherPackage, 0)
			if listed.Code != 0 {
				return false
			}
			if !slices.Contains(outputLines(listed.Out), "package:"+legacyLauncherPackage) {
				return true
			}
		}
		removed := g.shell("pm uninstall --user 0 "+legacyLauncherPackage, 0)
		if removed.Code != 0 || lastNonEmptyLine(removed.Out) != "Success" {
			m.Log.Warnf("实例 %d 卸载旧桌面失败，下次开机再试: %s", i, removed.Out)
			return false
		}
	}
	if oldHome {
		m.showListHome(i, g)
	}
	return true
}

// ensureListLauncher only migrates an initialized instance on a fresh launch. The previous start may have
// been interrupted while the emulator kept running, so even setupOwed can have a user app in front.
func (m *Manager) ensureListLauncher(i int, mode bootSetup, g guestIO) {
	if mode != setupLaunched || !regularFile(m.Root.LauncherAPK()) {
		return
	}
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return
	}
	// The record says what we installed, not what the user has since selected in Settings.
	previous, _ := meta.Get("launcher").Str()
	switch previous {
	case lightLauncherPackage:
		if code, _ := meta.Get("launcherVersionCode").Int(); code >= root.LauncherVersionCode || !m.updateListLauncher(i, g) {
			return
		}
	case legacyLauncherPackage, "pixel":
		if previous == "pixel" {
			previous = pixelLauncherPackage
		}
		pending, _ := meta.Get("launcherMigrationFrom").Str()
		if !m.migrateListHome(i, g, previous, pending) {
			return
		}
	default:
		return
	}
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set("launcher", jsonord.NewString(lightLauncherPackage))
		meta.Set("launcherVersionCode", jsonord.NewInt(root.LauncherVersionCode))
		meta.Delete("launcherMigrationFrom")
		return nil
	}); err != nil {
		m.Log.Warnf("实例 %d 已切换应用列表桌面，但初始化记录没更新: %v", i, err)
		return
	}
	if previous != lightLauncherPackage {
		m.Log.Infof("实例 %d 桌面已换成应用列表", i)
	}
}
