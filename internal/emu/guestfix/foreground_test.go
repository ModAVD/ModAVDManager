package guestfix

import (
	"errors"
	"strings"
	"testing"
	"time"

	"modavd/internal/ndkfix"
	"modavd/internal/vkfix"
)

// TestMountAllowed: an owed fix is mounted only when nothing anybody uses is in front: the default home app,
// SystemUI, or no resumed activity at all. Everything else, unreadable output included, defers it.
func TestMountAllowed(t *testing.T) {
	const (
		homeLight = "home: de.jrpie.android.launcher/de.jrpie.android.launcher.ui.HomeActivity\r\n"
		homePixel = "home: com.google.android.apps.nexuslauncher/com.android.launcher3.uioverrides.QuickstepLauncher\r\n"
	)
	cases := []struct {
		name    string
		out     string
		allowed bool
		front   string
	}{
		{"light launcher in front", "top:   topResumedActivity=ActivityRecord{1d5b2a5 u0 de.jrpie.android.launcher/.ui.HomeActivity t5}\r\n" +
			homeLight, true, "de.jrpie.android.launcher"},
		{"pixel launcher (recents) in front", "top: mResumedActivity: ActivityRecord{77 u0 com.google.android.apps.nexuslauncher/" +
			"com.android.launcher3.uioverrides.QuickstepLauncher t2}\n" + homePixel, true, "com.google.android.apps.nexuslauncher"},
		{"game in front", "top:     mResumedActivity: ActivityRecord{9f1 u0 com.miHoYo.hkrpg/com.mihoyo.combosdk.ComboSDKActivity t12}\r\n" +
			homeLight, false, "com.miHoYo.hkrpg"},
		{"settings in front", "top: topResumedActivity=ActivityRecord{3 u0 com.android.settings/.Settings t9}\n" + homeLight,
			false, "com.android.settings"},
		{"systemui in front", "top: topResumedActivity=ActivityRecord{4 u0 com.android.systemui/.SomeActivity t3}\n" + homeLight,
			true, "com.android.systemui"},
		{"nothing resumed", "top:   topResumedActivity=null\nhome: \n", true, "无"},
		// grep -m1 ends dumpsys early: its "Broken pipe" comes on a line of its own
		{"broken pipe noise", "Broken pipe\r\ntop:   topResumedActivity=ActivityRecord{1 u0 de.jrpie.android.launcher/.ui.HomeActivity t5}\r\n" +
			"Broken pipe\r\n" + homeLight, true, "de.jrpie.android.launcher"},
		// the home app in front but no default home known: cannot tell it is home
		{"home unresolved", "top: topResumedActivity=ActivityRecord{1 u0 com.android.launcher3/.Launcher t1}\nhome: No activity found\n",
			false, "com.android.launcher3"},
		{"home tag missing", "top: topResumedActivity=ActivityRecord{1 u0 de.jrpie.android.launcher/.ui.HomeActivity t5}\n",
			false, "de.jrpie.android.launcher"},
		// no default home: the resolver; android's chooser activities can sit over a game, so it is no home screen
		{"resolver as home", "top: topResumedActivity=ActivityRecord{2 u0 android/com.android.internal.app.ChooserActivity t8}\n" +
			"home: android/com.android.internal.app.ResolverActivity\n", false, "android"},
		{"dumpsys gave nothing", "top: \r\n" + homeLight, false, ""},
		{"no component in the record", "top: topResumedActivity=ActivityRecord{1 u0 t1}\n" + homeLight, false, ""},
		{"not a package name", "top: topResumedActivity=ActivityRecord{1 u0 9bad/.A t1}\n" + homeLight, false, ""},
		{"adb failed", "error: device 'emulator-20030' not found\r\n", false, ""},
		{"no output", "", false, ""},
	}
	for _, c := range cases {
		allowed, front := MountAllowed(c.out)
		if allowed != c.allowed || front != c.front {
			t.Errorf("%s: MountAllowed = %v %q, want %v %q", c.name, allowed, front, c.allowed, c.front)
		}
	}
}

func TestComponentPackage(t *testing.T) {
	cases := []struct {
		in  string
		pkg string
		ok  bool
	}{
		{"com.android.launcher3/.Launcher", "com.android.launcher3", true},
		{"ActivityRecord{c5a u0 com.x_y.Z9/.A t9}", "com.x_y.Z9", true},
		{"{com.a/.B}", "com.a", true},
		{"android/com.android.internal.app.ResolverActivity", "android", true},
		{"No activity found", "", false},
		{"9bad/.A", "9bad", false},
		{"/.A", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		if pkg, ok := componentPackage(c.in); pkg != c.pkg || ok != c.ok {
			t.Errorf("componentPackage(%q) = %q %v, want %q %v", c.in, pkg, ok, c.pkg, c.ok)
		}
	}
}

func TestForegroundProbeScript(t *testing.T) {
	for _, s := range []string{
		`echo "top: $(dumpsys activity activities | grep -m1 -E 'topResumedActivity|mResumedActivity')"`,
		`echo "home: $(cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME | tail -n1)"`,
	} {
		if !strings.Contains(ForegroundProbeScript, s) {
			t.Errorf("probe lacks %s: %s", s, ForegroundProbeScript)
		}
	}
	// read-only, no root
	if strings.Contains(ForegroundProbeScript, "su ") {
		t.Errorf("probe uses su: %s", ForegroundProbeScript)
	}
}

// TestDeferredReport: owed fixes left out because the guest is in use stay owed only while the image needs
// one and it is not mounted (or that cannot be read); one warning names those, what is in the way and the deadline.
func TestDeferredReport(t *testing.T) {
	now := time.Date(2026, 10, 28, 18, 0, 0, 0, time.Local)
	until := now.Add(25*time.Minute + 30*time.Second)
	const (
		both    = "实例 3 的客体 Vulkan 驱动补丁、ARM 转译层补丁还没挂："
		front   = "现在有应用在前台，挂上要重启 zygote；关掉应用后在 18:25 前再 start 一次，过了这个时间就等下次开机自动挂"
		install = "现在有安装正在进行，挂上要重启 zygote；等安装完在 18:25 前再 start 一次，过了这个时间就等下次开机自动挂"
	)
	orig := gfLine(gfVK, "image "+vkfix.OrigSHA256) + gfLine(gfNDK, "image "+ndkfix.OrigSHA256)
	game := ForegroundBlocker("com.miHoYo.hkrpg")
	cases := []struct {
		name    string
		out     string
		b       MountBlocker
		until   time.Time
		pending bool
		warn    string   // the one warning, exact ("" none)
		infos   []string // parts of the info lines, in order
	}{
		{"both missing, game in front", orig, game, until, true, both + front + "（前台: com.miHoYo.hkrpg）", nil},
		{"both missing, front unreadable", orig, ForegroundBlocker(""), until, true,
			both + front + "（读不出前台是什么，按有应用在用处理）", nil},
		// an instance an older modavd booted: Vulkan mounted, the translator not
		{"translator missing", gfLine(gfVK, "mounted") + gfLine(gfNDK, "image "+ndkfix.OrigSHA256), game, until, true,
			"实例 3 的ARM 转译层补丁还没挂：" + front + "（前台: com.miHoYo.hkrpg）", []string{"客体 Vulkan 驱动补丁: 本次开机已挂上"}},
		{"check unreadable", "error: device offline\n", game, until, true,
			both + front + "（前台: com.miHoYo.hkrpg；这次开机挂没挂也读不出: error: device offline）", nil},
		{"check gave nothing", "", game, until, true, both + front + "（前台: com.miHoYo.hkrpg；这次开机挂没挂也读不出: 无输出）", nil},
		{"missing, install running", orig, InstallBlocker(nil), until, true, both + install, nil},
		{"install lock unreadable", orig, InstallBlocker(errors.New("拒绝访问。")), until, true,
			both + install + "（安装锁读不了（拒绝访问。），按有安装正在进行处理）", nil},
		{"deadline passed", orig, game, now.Add(-5 * time.Minute), true,
			both + "现在有应用在前台，挂上要重启 zygote；这次开机接着做设置的期限（17:55）已过，等下次开机自动挂（前台: com.miHoYo.hkrpg）", nil},
		{"deadline unknown", orig, game, time.Time{}, true,
			both + "现在有应用在前台，挂上要重启 zygote；关掉应用后再 start 一次，或下次开机自动挂（前台: com.miHoYo.hkrpg）", nil},
		{"both mounted already", gfLine(gfVK, "mounted") + gfLine(gfNDK, "mounted"), game, until, false, "",
			[]string{"客体 Vulkan 驱动补丁: 本次开机已挂上", "ARM 转译层补丁: 本次开机已挂上"}},
		{"patched or unexpected images", gfLine(gfVK, "image "+vkfix.FixSHA256) + gfLine(gfNDK, "image "+strings.Repeat("cd", 32)),
			InstallBlocker(nil), until, false, "", []string{"已是补丁版", "不是预期的镜像版本"}},
		{"no translator in the image", gfLine(gfVK, "mounted") + gfLine(gfNDK, "absent"), game, until, false, "",
			[]string{"本次开机已挂上", "镜像里没有ARM 转译层库"}},
	}
	for _, c := range cases {
		pending, reports := DeferredReport(3, c.out, c.b, c.until, now, gfAll)
		var warns, infos []string
		for _, r := range reports {
			if r.Warn {
				warns = append(warns, r.Msg)
			} else {
				infos = append(infos, r.Msg)
			}
		}
		if pending != c.pending {
			t.Errorf("%s: pending %v", c.name, pending)
		}
		if c.warn == "" && len(warns) != 0 || c.warn != "" && (len(warns) != 1 || warns[0] != c.warn) {
			t.Errorf("%s: warnings %q, want %q", c.name, warns, c.warn)
		}
		if len(infos) != len(c.infos) {
			t.Errorf("%s: infos %q, want %q", c.name, infos, c.infos)
			continue
		}
		for k, s := range c.infos {
			if !strings.HasPrefix(infos[k], "实例 3 ") || !strings.Contains(infos[k], s) {
				t.Errorf("%s: info %q lacks %q", c.name, infos[k], s)
			}
		}
	}
}
