package emu

import (
	"context"
	"strings"
	"time"

	"modavd/internal/adb"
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

	launcher := m.installLauncher(ctx, i, true)

	// Without a usable GPU driver the guest falls back to SwiftShader: the picture is right, but the title screen
	// alone takes 6.6 cores. Record it and say so instead of putting up with it silently.
	res := m.shell(ctx, i, "dumpsys SurfaceFlinger | grep GLES", 0)
	renderer := ""
	if res.Code == 0 {
		renderer = glesRenderer(res.Out)
	}
	software := strings.Contains(strings.ToLower(renderer), "swiftshader")
	if software {
		m.Log.Warnf("ModAVD 实例 %d 正在用软件渲染（%s）：没有可用的显卡驱动，游戏会占满 CPU，请更新显卡驱动", i, renderer)
	}
	if ctx.Err() != nil {
		// the commands above were cut short: do not record a half run, the next boot does it again
		return
	}

	if err := m.writeInitMeta(i, len(failures) == 0, launcher, renderer, software, failures); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 初始化结果没写进 mas-avd.json，下次开机重做: %v", i, err)
	}
	if len(failures) > 0 {
		m.Log.Warnf("ModAVD 实例 %d 初始化有失败项，下次开机重试: %s", i, pyList(failures))
	} else {
		m.Log.Infof("ModAVD 实例 %d 初始化完成（桌面: %s）", i, launcher)
	}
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
// keep their place, new ones are appended in its keyword order.
func (m *Manager) writeInitMeta(i int, ok bool, launcher, renderer string, software bool, failures []string) error {
	return m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		errsList := make([]*jsonord.Value, len(failures))
		for k, f := range failures {
			errsList[k] = jsonord.NewString(f)
		}
		meta.Set("initialized", jsonord.NewBool(ok))
		meta.Set("initializedAt", jsonord.NewString(root.NowISO()))
		meta.Set("launcher", jsonord.NewString(launcher))
		meta.Set("renderer", jsonord.NewString(renderer))
		meta.Set("softwareRenderer", jsonord.NewBool(software))
		meta.Set("initErrors", jsonord.NewArray(errsList...))
		return nil
	})
}

// installLauncher installs the list-only launcher, makes it home and removes the stock launcher for user 0
// (AUTO-MAS _install_launcher). Returns the launcher in use: its package, or "pixel" when the package has none or a
// step failed. removePixel is false when an initialized instance is switched over: ensurePixelLauncherRemoved runs
// right after and only removes the stock launcher when it is still listed (on older instances it is long gone).
func (m *Manager) installLauncher(ctx context.Context, i int, removePixel bool) string {
	apkPath := m.Root.LauncherAPK()
	if !regularFile(apkPath) {
		return "pixel"
	}
	res := m.ADB.Run(ctx, adb.RunOptions{Serial: m.Root.Ports().Serial(i), Timeout: installLauncherTimeout, Reregister: true},
		"install", "-r", apkPath)
	if res.Code != 0 || !strings.Contains(res.Out, "Success") {
		m.Log.Warnf("实例 %d 安装轻量桌面失败: %s", i, res.Out)
		return "pixel"
	}

	// The stock launcher is uninstalled for user 0 (the system partition keeps it; `cmd package install-existing`
	// restores it), not disabled: disabling sends PACKAGE_CHANGED, SystemUI's OverviewProxyService then looks for
	// the stock launcher's recents service and crashes on null, which breaks the home switch transition and leaves
	// only the wallpaper on the first boot. Uninstalling sends PACKAGE_REMOVED, which it ignores (10-08). The removal
	// is waited for until it is on disk (pixelLauncherRemoveScript); one that fails is retried at the next boot
	// (ensurePixelLauncherRemoved), the light launcher is home all the same.
	if res := m.shell(ctx, i, "cmd package set-home-activity "+lightLauncherHome, 0); res.Code != 0 {
		m.Log.Warnf("实例 %d 设置轻量桌面失败: %s", i, res.Out)
		return "pixel"
	}
	// The old µLauncher used a different package and signing key. Remove its user install only after the new HOME is set.
	_ = m.shell(ctx, i, "pm uninstall --user 0 "+legacyLauncherPackage, 0)
	if removePixel {
		ok, saved, out := m.removePixelLauncher(ctx, i)
		if r := pixelLauncherRemoveReport(i, "卸载原生 Pixel 桌面", ok, saved, out); r.warn {
			m.logReport(r)
		}
	}
	if res := m.shell(ctx, i, "input keyevent KEYCODE_HOME", 0); res.Code != 0 {
		m.Log.Warnf("实例 %d 回到轻量桌面失败: %s", i, res.Out)
	}
	return lightLauncherPackage
}

// ensureListLauncher upgrades an initialized instance that still points at µLauncher or Pixel. The component is
// optional, so a missing APK leaves the existing desktop untouched and the next boot can retry after the package is
// supplied.
func (m *Manager) ensureListLauncher(ctx context.Context, i int) {
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return
	}
	if launcher, _ := meta.Get("launcher").Str(); launcher == lightLauncherPackage {
		return
	}
	if !regularFile(m.Root.LauncherAPK()) {
		return
	}
	if launcher := m.installLauncher(ctx, i, false); launcher != lightLauncherPackage {
		return
	}
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set("launcher", jsonord.NewString(lightLauncherPackage))
		return nil
	}); err != nil {
		m.Log.Warnf("实例 %d 已切换应用列表桌面，但初始化记录没更新: %v", i, err)
		return
	}
	m.Log.Infof("实例 %d 桌面已换成应用列表", i)
}
