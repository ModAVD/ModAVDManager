package guesthome

import (
	"modavd/internal/adb"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A missing APK or instance record must not even probe the guest.
func TestEnsureListLauncherSkips(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	meta := `{"instances":{"2":{"initialized":true,"launcher":"` + LegacyPackage + `"}}}`
	writeTestFile(t, r.MetadataPath(), meta)
	m := Service{Root: r, Log: logx.Nop()}
	m.EnsureClassic(2, true, IO{})
	testutil.WriteLauncherFixture(t, r.Dir, []byte("apk"))
	m.EnsureClassic(3, true, IO{})
	if got, err := os.ReadFile(r.MetadataPath()); err != nil || string(got) != meta {
		t.Fatalf("metadata changed: %s, %v", got, err)
	}
}

func TestEnsureListLauncher(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	launcherPath := testutil.WriteLauncherFixture(t, r.Dir, []byte("apk"))
	m := Service{Root: r, Log: logx.Nop()}
	type step struct {
		command string
		result  adb.Result
	}
	home := func(component string) step {
		return step{ResolveHomeCommand, adb.Result{Out: "priority=0\r\n" + component + "\r\n"}}
	}
	legacy := home(LegacyPackage + "/.ui.HomeActivity")
	pixel := home(ClassicStockPackage + "/com.android.launcher3.uioverrides.QuickstepLauncher")
	list := home(HomeComponent)
	install := step{"install -r " + launcherPath, adb.Result{Out: "Success\n"}}
	set := step{"cmd package set-home-activity --user 0 " + HomeComponent, adb.Result{}}
	uninstall := step{"pm uninstall --user 0 " + LegacyPackage, adb.Result{Out: "Success\n"}}
	listLegacy := "pm list packages --user 0 " + LegacyPackage
	show := step{"input keyevent KEYCODE_HOME", adb.Result{}}
	version := func(line string) step {
		return step{"pm list packages --show-versioncode --user 0 " + Package, adb.Result{Out: line}}
	}
	versionCode := func(delta int) step {
		return version("package:" + Package + " versionCode:" + strconv.Itoa(testutil.LauncherFixtureCode+delta))
	}
	v1 := versionCode(-1)
	v2 := versionCode(0)
	for _, tc := range []struct {
		name, recorded string
		launched       bool
		steps          []step
		switched       bool
	}{
		{"adopted", LegacyPackage, false, nil, false},
		{"owed", LegacyPackage, false, nil, false},
		{"older list", Package, true, []step{v1, list, install}, true},
		{"older list inactive", Package, true, []step{v1, pixel}, false},
		{"older list install failed", Package, true, []step{v1, list, {install.command, adb.Result{Code: 1}}}, false},
		{"same version", Package, true, []step{v2}, true},
		{"newer version", Package, true, []step{versionCode(1)}, false},
		{"similar package", Package, true, []step{version("package:" + Package + ".other versionCode:1")}, false},
		{"unknown record", root.FossifyLauncherPackage, true, nil, false},
		{"legacy now Pixel", LegacyPackage, true, []step{pixel}, false},
		{"Pixel now legacy", "pixel", true, []step{legacy}, false},
		{"third party", LegacyPackage, true, []step{home("other.home/.Home")}, false},
		{"manual list selection", LegacyPackage, true, []step{list}, false},
		{"resolver", "pixel", true, []step{home("android/.ResolverActivity")}, false},
		{"malformed", LegacyPackage, true, []step{home(LegacyPackage + "/")}, false},
		{"probe failed", LegacyPackage, true, []step{{ResolveHomeCommand, adb.Result{Code: 1, Out: legacy.result.Out}}}, false},
		{"install failed", "pixel", true, []step{pixel, {install.command, adb.Result{Code: 1}}}, false},
		{"set failed", LegacyPackage, true, []step{legacy, install, {set.command, adb.Result{Code: 1}}}, false},
		{"switch not confirmed", LegacyPackage, true, []step{legacy, install, set, legacy}, false},
		{"lost Pixel confirmation", "pixel", true, []step{pixel, install, set, {ResolveHomeCommand, adb.Result{Code: 1}}}, false},
		{"uninstall failed", LegacyPackage, true, []step{legacy, install, set, list, {uninstall.command, adb.Result{Code: 1}}}, false},
		{"legacy", LegacyPackage, true, []step{legacy, install, set, list, uninstall, show}, true},
		{"Pixel", "pixel", true, []step{pixel, install, set, list, show}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := `{"instances":{"1":{"initialized":true,"launcher":"` + tc.recorded + `"}}}`
			writeTestFile(t, r.MetadataPath(), before)
			steps := tc.steps
			attempted := false
			next := func(command string) adb.Result {
				t.Helper()
				if len(steps) == 0 || steps[0].command != command {
					t.Fatalf("unexpected command %q, remaining steps: %v", command, steps)
				}
				if command == set.command {
					attempted = true
				}
				res := steps[0].result
				steps = steps[1:]
				return res
			}
			g := IO{
				Shell: func(cmd string, _ time.Duration) adb.Result { return next(cmd) },
				ADB:   func(_ time.Duration, args ...string) adb.Result { return next(strings.Join(args, " ")) },
			}
			m.EnsureClassic(1, tc.launched, g)
			if len(steps) != 0 {
				t.Fatalf("missing steps: %v", steps)
			}
			if !tc.switched && !attempted {
				if got, err := os.ReadFile(r.MetadataPath()); err != nil || string(got) != before {
					t.Fatalf("metadata changed: %s, %v", got, err)
				}
				return
			}
			if !tc.switched {
				meta := r.InstanceMeta(1)
				if got, _ := meta.Get("launcher").Str(); got != tc.recorded || !meta.Has("launcherMigrationFrom") {
					t.Fatalf("pending migration lost or recorded as complete: %q", got)
				}
				// A pending switch still leaves a third-party HOME and a running instance alone.
				m.EnsureClassic(1, false, g)
				steps = []step{home("other.home/.Home")}
				m.EnsureClassic(1, true, g)
				if len(steps) != 0 || !r.InstanceMeta(1).Has("launcherMigrationFrom") {
					t.Fatal("expected only a HOME probe")
				}
				// Android switched, but we lost the confirmation or the final write. Never press HOME again.
				steps = []step{list, v2}
				if tc.recorded == LegacyPackage {
					if tc.name == "uninstall failed" {
						steps = append(steps, step{listLegacy, adb.Result{Out: "package:" + LegacyPackage + "\r\n"}}, uninstall)
					} else {
						steps = append(steps, step{listLegacy, adb.Result{Out: "package:" + LegacyPackage + ".other"}})
					}
				}
				m.EnsureClassic(1, true, g)
				if len(steps) != 0 {
					t.Fatalf("missing recovery steps: %v", steps)
				}
			}
			if r.InstanceMeta(1).Has("launcherMigrationFrom") {
				t.Fatal("completed migration still pending")
			}
			if got, _ := r.InstanceMeta(1).Get("launcher").Str(); got != Package {
				t.Fatalf("launcher = %q", got)
			}
			if code, _ := r.InstanceMeta(1).Get("launcherVersionCode").Int(); code != testutil.LauncherFixtureCode {
				t.Fatalf("launcherVersionCode = %d", code)
			}
			m.EnsureClassic(1, true, g) // no second migration
		})
	}
}

func TestPixelLauncherListed(t *testing.T) {
	for out, want := range map[string]bool{
		"package:com.google.android.apps.nexuslauncher\r\n":     true,
		"package:com.google.android.apps.nexuslauncher.extra\n": false,
		"": false,
		"package:de.jrpie.android.launcher\npackage:com.google.android.apps.nexuslauncher": true,
	} {
		if got := pixelLauncherListed(out); got != want {
			t.Errorf("%q: %v", out, got)
		}
	}
}

func TestPixelLauncherRemoveResult(t *testing.T) {
	for _, c := range []struct {
		res       adb.Result
		ok, saved bool
	}{
		{adb.Result{Out: "Success\r\nSAVED\r\n"}, true, true},
		{adb.Result{Out: "Success\nUNSAVED\n"}, true, false},
		{adb.Result{Code: 1, Out: "Failure [not installed for 0]\n"}, false, false},
		{adb.Result{Code: -1, Out: "adb shell 超时（45 秒）\nSAVED"}, false, false},
		{adb.Result{Out: "Success\n"}, false, false},
	} {
		if ok, saved := pixelLauncherRemoveResult(c.res); ok != c.ok || saved != c.saved {
			t.Errorf("%+v: %v %v", c.res, ok, saved)
		}
	}
}

func TestPixelLauncherRemoveReport(t *testing.T) {
	for _, c := range []struct {
		ok, saved bool
		out       string
		warn      bool
		has       string
	}{
		{true, true, "Success\nSAVED\n", false, "实例 2 做：已卸载并写盘"},
		{true, false, "Success\nUNSAVED\n", true, "实例 2 做：已卸载，但 20 秒内没见系统写盘，下次开机会再检查"},
		{false, false, "Failure [DELETE_FAILED_INTERNAL_ERROR]\n", true, "实例 2 做失败，下次开机再试: Failure [DELETE_FAILED_INTERNAL_ERROR]"},
		{false, false, "", true, "失败，下次开机再试: 无输出"},
	} {
		r := pixelLauncherRemoveReport(2, "做", c.ok, c.saved, c.out)
		if r.warn != c.warn || !strings.Contains(r.msg, c.has) {
			t.Errorf("%+v: %+v", c, r)
		}
	}
}

// The removal runs inside `su 0 sh -c '...'` (no single quote), uninstalls for user 0 only, and waits on the file
// the package manager writes the per-user state to.
func TestPixelLauncherRemoveScript(t *testing.T) {
	s := pixelLauncherRemoveScript
	for _, want := range []string{"pm uninstall --user 0 " + ClassicStockPackage + " || exit 1",
		"/data/system/users/0/package-restrictions.xml", "stat -c %y", "echo SAVED", "echo UNSAVED", "-lt 40", "sleep 0.5"} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q: %s", want, s)
		}
	}
	if strings.Contains(s, "'") {
		t.Error("script has a single quote")
	}
	if strings.Index(s, "b=$(stat") < strings.Index(s, "pm uninstall") {
		t.Error("the time before the write is taken before pm returns")
	}
	if pixelLauncherRemoveTimeout <= 20*time.Second {
		t.Errorf("timeout %v does not cover the 20 s wait", pixelLauncherRemoveTimeout)
	}
}

func TestLauncherIdentifiers(t *testing.T) {
	if HomeComponent != "com.modavd.applist/.MainActivity" || LegacyPackage != "de.jrpie.android.launcher" ||
		ClassicStockPackage != "com.google.android.apps.nexuslauncher" {
		t.Error("launcher constants changed")
	}
}
