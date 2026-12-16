//go:build windows

package emu

import (
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestGlesRenderer(t *testing.T) {
	out := "------------RE GLES------------\r\nGLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0\r\n"
	want := "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0"
	if got := glesRenderer(out); got != want {
		t.Errorf("glesRenderer = %q", got)
	}
	if got := glesRenderer("------------RE GLES------------"); got != "" {
		t.Errorf("header only: %q", got)
	}
	sw := glesRenderer("  GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (Google SwiftShader), OpenGL ES 3.0")
	if !strings.Contains(strings.ToLower(sw), "swiftshader") {
		t.Errorf("swiftshader line: %q", sw)
	}
}

// TestIsSoftwareRenderer (ModAVD/ModAVD#612): the new engine's software rendering is lavapipe (llvmpipe), the
// classic one's SwiftShader; a hardware driver's own string is not software.
func TestIsSoftwareRenderer(t *testing.T) {
	for in, want := range map[string]bool{
		"GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (Google SwiftShader), OpenGL ES 3.0":                       true,
		"GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (lavapipe (Mesa 24.2)), OpenGL ES 3.2":                     true,
		"GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (llvmpipe (Mesa 24.2)), OpenGL ES 3.2":                     true,
		"GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0": false,
		"GLES: Google (Intel), Android Emulator OpenGL ES Translator (Intel(R) UHD Graphics), OpenGL ES 3.2":                          false,
		"": false,
	} {
		if got := isSoftwareRenderer(in); got != want {
			t.Errorf("isSoftwareRenderer(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestPyList(t *testing.T) {
	if got := pyList([]string{"基础设置: x", "禁用预装应用: y"}); got != "['基础设置: x', '禁用预装应用: y']" {
		t.Errorf("pyList = %q", got)
	}
	if got := pyList(nil); got != "[]" {
		t.Errorf("empty pyList = %q", got)
	}
	// what Python prints for these strings
	for in, want := range map[string]string{
		"plain":             `'plain'`,
		"it's":              `"it's"`,
		`say "hi"`:          `'say "hi"'`,
		`both ' and "`:      `'both \' and "'`,
		"two\r\nlines\ttab": `'two\r\nlines\ttab'`,
		`back\slash`:        `'back\\slash'`,
		"bell\x07 del\x7f":  `'bell\x07 del\x7f'`,
		"失败: Failure [X]":   `'失败: Failure [X]'`,
	} {
		if got := pyRepr(in); got != want {
			t.Errorf("pyRepr(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestWriteInitMeta: the first-boot result lands in instances.<i> in AUTO-MAS's key order, other keys and instances
// untouched, and initialized reads it back with Python truthiness.
func TestWriteInitMeta(t *testing.T) {
	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	before := `{"adbServerPort": 20089, "instances": {"1": {"memoryMb": 4096}, "2": {"memoryMb": 6144, "initialized": false, "createdAt": "2026-10-28T10:00:00"}}}`
	if err := os.WriteFile(r.MetadataPath(), []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	m := &Manager{Root: r, Log: logx.Nop()}
	if m.initialized(2) {
		t.Fatal("initialized before the first boot")
	}
	renderer := "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0"
	// The classic first boot records no render setting ("" keeps the record as it was).
	if err := m.writeInitMeta(2, true, lightLauncherPackage, renderer, false, "", nil); err != nil {
		t.Fatal(err)
	}
	if !m.initialized(2) {
		t.Error("not initialized after writeInitMeta")
	}
	meta := r.InstanceMeta(2)
	wantKeys := []string{"memoryMb", "initialized", "createdAt", "initializedAt", "launcher", "renderer",
		"softwareRenderer", "initErrors", "launcherVersionCode"}
	if got := meta.Keys(); !reflect.DeepEqual(got, wantKeys) {
		t.Errorf("keys %q, want %q", got, wantKeys)
	}
	if s, _ := meta.Get("launcher").Str(); s != lightLauncherPackage {
		t.Errorf("launcher = %q", s)
	}
	if at, _ := meta.Get("initializedAt").Str(); len(at) != len("2026-10-28T15:04:05") || strings.ContainsAny(at, "Z+") {
		t.Errorf("initializedAt = %q", at)
	}
	if items := meta.Get("initErrors").Items(); items == nil || len(items) != 0 {
		t.Errorf("initErrors = %v", items)
	}
	if mem, _ := r.InstanceMeta(1).Get("memoryMb").Int(); mem != 4096 {
		t.Error("another instance changed")
	}

	// failures: initialized stays false, the errors are kept for the next boot's retry
	if err := m.writeInitMeta(2, false, "pixel", "", false, "", []string{"禁用预装应用: x"}); err != nil {
		t.Fatal(err)
	}
	if m.initialized(2) {
		t.Error("initialized despite failures")
	}
	if items := r.InstanceMeta(2).Get("initErrors").Items(); len(items) != 1 {
		t.Errorf("initErrors = %v", items)
	}

	// an instance that has no entry yet gets one
	if err := m.writeInitMeta(3, true, "pixel", "", false, "", nil); err != nil || !m.initialized(3) {
		t.Errorf("new entry: %v", err)
	}

	// ModAVD/ModAVD#612: the new engine's first boot records the render setting the detection was made with, right
	// after softwareRenderer.
	if err := m.writeInitMeta(4, true, "pixel", renderer, true, "software", nil); err != nil {
		t.Fatal(err)
	}
	wantKeys4 := []string{"initialized", "initializedAt", "launcher", "renderer", "softwareRenderer", "gpuMode",
		"initErrors"}
	if got := r.InstanceMeta(4).Keys(); !reflect.DeepEqual(got, wantKeys4) {
		t.Errorf("keys %q, want %q", got, wantKeys4)
	}
	if mode, _ := r.InstanceMeta(4).Get("gpuMode").Str(); mode != "software" {
		t.Errorf("gpuMode = %q", mode)
	}

	// ModAVD/ModAVD#612: a renderer read that gave nothing records nothing. It does not overwrite a good record
	// (the next boot could then never tell it has to read again) ...
	if err := m.writeInitMeta(4, true, "pixel", "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.InstanceMeta(4).Get("renderer").Str(); got != renderer {
		t.Errorf("an empty read overwrote the renderer: %q", got)
	}
	if mode, _ := r.InstanceMeta(4).Get("gpuMode").Str(); mode != "software" {
		t.Errorf("an empty read overwrote gpuMode: %q", mode)
	}
	// ... and it adds no empty keys to an instance that had none.
	if err := m.writeInitMeta(5, true, "pixel", "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"renderer", "softwareRenderer", "gpuMode"} {
		if r.InstanceMeta(5).Get(key) != nil {
			t.Errorf("an empty read recorded %s", key)
		}
	}
}

func TestJSONTruthy(t *testing.T) {
	for in, want := range map[string]bool{
		"true": true, "false": false, "null": false, "1": true, "0": false, "0.0": false, "-0.5": true, "2e3": true,
		`""`: false, `"no"`: true, "[]": false, "[0]": true, "{}": false, `{"a": 1}`: true,
	} {
		v, err := jsonord.Parse([]byte(in))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := jsonTruthy(v); got != want {
			t.Errorf("jsonTruthy(%s) = %v, want %v", in, got, want)
		}
	}
	if jsonTruthy(nil) {
		t.Error("a missing key is truthy")
	}
}

// A missing APK or instance record must not even probe the guest.
func TestEnsureListLauncherSkips(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	meta := `{"instances":{"2":{"initialized":true,"launcher":"` + legacyLauncherPackage + `"}}}`
	writeTestFile(t, r.MetadataPath(), meta)
	m := &Manager{Root: r, Log: logx.Nop()}
	m.ensureListLauncher(2, setupLaunched, guestIO{})
	writeTestFile(t, r.LauncherAPK(), "apk")
	m.ensureListLauncher(3, setupLaunched, guestIO{})
	if got, err := os.ReadFile(r.MetadataPath()); err != nil || string(got) != meta {
		t.Fatalf("metadata changed: %s, %v", got, err)
	}
}

func TestEnsureListLauncher(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, r.LauncherAPK(), "apk")
	m := &Manager{Root: r, Log: logx.Nop()}
	type step struct {
		command string
		result  adb.Result
	}
	home := func(component string) step {
		return step{resolveHome, adb.Result{Out: "priority=0\r\n" + component + "\r\n"}}
	}
	legacy := home(legacyLauncherPackage + "/.ui.HomeActivity")
	pixel := home(pixelLauncherPackage + "/com.android.launcher3.uioverrides.QuickstepLauncher")
	list := home(lightLauncherHome)
	install := step{"install -r " + r.LauncherAPK(), adb.Result{Out: "Success\n"}}
	set := step{"cmd package set-home-activity --user 0 " + lightLauncherHome, adb.Result{}}
	uninstall := step{"pm uninstall --user 0 " + legacyLauncherPackage, adb.Result{Out: "Success\n"}}
	listLegacy := "pm list packages --user 0 " + legacyLauncherPackage
	show := step{"input keyevent KEYCODE_HOME", adb.Result{}}
	version := func(line string) step {
		return step{"pm list packages --show-versioncode --user 0 " + lightLauncherPackage, adb.Result{Out: line}}
	}
	versionCode := func(delta int) step {
		return version("package:" + lightLauncherPackage + " versionCode:" + strconv.Itoa(root.LauncherVersionCode+delta))
	}
	v1 := versionCode(-1)
	v2 := versionCode(0)
	for _, tc := range []struct {
		name, recorded string
		mode           bootSetup
		steps          []step
		switched       bool
	}{
		{"adopted", legacyLauncherPackage, setupAdopted, nil, false},
		{"owed", legacyLauncherPackage, setupOwed, nil, false},
		{"older list", lightLauncherPackage, setupLaunched, []step{v1, list, install}, true},
		{"older list inactive", lightLauncherPackage, setupLaunched, []step{v1, pixel}, false},
		{"older list install failed", lightLauncherPackage, setupLaunched, []step{v1, list, {install.command, adb.Result{Code: 1}}}, false},
		{"same version", lightLauncherPackage, setupLaunched, []step{v2}, true},
		{"newer version", lightLauncherPackage, setupLaunched, []step{versionCode(1)}, false},
		{"similar package", lightLauncherPackage, setupLaunched, []step{version("package:" + lightLauncherPackage + ".other versionCode:1")}, false},
		{"unknown record", root.FossifyLauncherPackage, setupLaunched, nil, false},
		{"legacy now Pixel", legacyLauncherPackage, setupLaunched, []step{pixel}, false},
		{"Pixel now legacy", "pixel", setupLaunched, []step{legacy}, false},
		{"third party", legacyLauncherPackage, setupLaunched, []step{home("other.home/.Home")}, false},
		{"manual list selection", legacyLauncherPackage, setupLaunched, []step{list}, false},
		{"resolver", "pixel", setupLaunched, []step{home("android/.ResolverActivity")}, false},
		{"malformed", legacyLauncherPackage, setupLaunched, []step{home(legacyLauncherPackage + "/")}, false},
		{"probe failed", legacyLauncherPackage, setupLaunched, []step{{resolveHome, adb.Result{Code: 1, Out: legacy.result.Out}}}, false},
		{"install failed", "pixel", setupLaunched, []step{pixel, {install.command, adb.Result{Code: 1}}}, false},
		{"set failed", legacyLauncherPackage, setupLaunched, []step{legacy, install, {set.command, adb.Result{Code: 1}}}, false},
		{"switch not confirmed", legacyLauncherPackage, setupLaunched, []step{legacy, install, set, legacy}, false},
		{"lost Pixel confirmation", "pixel", setupLaunched, []step{pixel, install, set, {resolveHome, adb.Result{Code: 1}}}, false},
		{"uninstall failed", legacyLauncherPackage, setupLaunched, []step{legacy, install, set, list, {uninstall.command, adb.Result{Code: 1}}}, false},
		{"legacy", legacyLauncherPackage, setupLaunched, []step{legacy, install, set, list, uninstall, show}, true},
		{"Pixel", "pixel", setupLaunched, []step{pixel, install, set, list, show}, true},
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
			g := guestIO{
				shell: func(cmd string, _ time.Duration) adb.Result { return next(cmd) },
				adb:   func(_ time.Duration, args ...string) adb.Result { return next(strings.Join(args, " ")) },
			}
			m.ensureListLauncher(1, tc.mode, g)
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
				m.ensureListLauncher(1, setupOwed, g)
				steps = []step{home("other.home/.Home")}
				m.ensureListLauncher(1, setupLaunched, g)
				if len(steps) != 0 || !r.InstanceMeta(1).Has("launcherMigrationFrom") {
					t.Fatal("expected only a HOME probe")
				}
				// Android switched, but we lost the confirmation or the final write. Never press HOME again.
				steps = []step{list, v2}
				if tc.recorded == legacyLauncherPackage {
					if tc.name == "uninstall failed" {
						steps = append(steps, step{listLegacy, adb.Result{Out: "package:" + legacyLauncherPackage + "\r\n"}}, uninstall)
					} else {
						steps = append(steps, step{listLegacy, adb.Result{Out: "package:" + legacyLauncherPackage + ".other"}})
					}
				}
				m.ensureListLauncher(1, setupLaunched, g)
				if len(steps) != 0 {
					t.Fatalf("missing recovery steps: %v", steps)
				}
			}
			if r.InstanceMeta(1).Has("launcherMigrationFrom") {
				t.Fatal("completed migration still pending")
			}
			if got, _ := r.InstanceMeta(1).Get("launcher").Str(); got != lightLauncherPackage {
				t.Fatalf("launcher = %q", got)
			}
			if code, _ := r.InstanceMeta(1).Get("launcherVersionCode").Int(); code != root.LauncherVersionCode {
				t.Fatalf("launcherVersionCode = %d", code)
			}
			m.ensureListLauncher(1, setupLaunched, g) // no second migration
		})
	}
}

func TestFirstBootConstants(t *testing.T) {
	masDebloat := []string{
		"com.google.android.googlequicksearchbox", "com.google.android.youtube", "com.google.android.apps.youtube.music",
		"com.google.android.gm", "com.google.android.apps.messaging", "com.google.android.dialer",
		"com.google.android.contacts", "com.google.android.apps.photos", "com.google.android.apps.maps",
		"com.google.android.apps.docs", "com.google.android.calendar", "com.google.android.deskclock",
		"com.google.android.apps.wellbeing", "com.google.android.as", "com.google.android.as.oss",
		"com.google.android.projection.gearhead", "com.google.android.marvin.talkback",
		"com.google.android.apps.restore", "com.google.android.feedback",
		"com.google.android.printservice.recommendation", "com.google.android.markup",
	}
	if !reflect.DeepEqual(debloatPackages, masDebloat) {
		t.Errorf("debloat list differs from AUTO-MAS DEBLOAT_PACKAGES: %q", debloatPackages)
	}
	if lightLauncherHome != "com.modavd.applist/.MainActivity" || legacyLauncherPackage != "de.jrpie.android.launcher" ||
		pixelLauncherPackage != "com.google.android.apps.nexuslauncher" {
		t.Error("launcher constants changed")
	}
}
