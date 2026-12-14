//go:build windows

package emu

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/lnkfix"
	"modavd/internal/root"
	"modavd/internal/win"
)

// TestAfterBootNextInit: the new engine's after-boot setup only disables
// Bluetooth on the first boot and records the instance initialized; a later
// boot does nothing. A failed step leaves it uninitialized for the next boot.
func TestAfterBootNextInit(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(r.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, r, spec)
	i := 6
	// No pending language/time-zone request: this test is about the init record and Bluetooth. The
	// regional step has its own test.
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next, Index: &i, filesOnly: true,
		Language: textPtr("preserve"), TimeZone: textPtr("preserve")}); err != nil {
		t.Fatal(err)
	}
	failBluetooth := false
	var commands []string
	m.ADB.Exec = func(_ context.Context, args []string, _, _ io.Writer) int {
		cmd := strings.Join(args, " ")
		commands = append(commands, cmd)
		if failBluetooth && strings.Contains(cmd, "svc bluetooth disable") {
			return 1
		}
		return 0
	}
	q := win.Process{PID: 4242, Created: 1234}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return q, true, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(sub string) int {
		n := 0
		for _, c := range commands {
			if strings.Contains(c, sub) {
				n++
			}
		}
		return n
	}
	run()
	if meta := m.Root.InstanceMeta(i); meta == nil || !jsonTruthy(meta.Get("initialized")) {
		t.Fatalf("not initialized after the first boot: %v", m.Root.InstanceMeta(i))
	}
	if count("svc bluetooth disable") != 1 {
		t.Fatalf("guest commands = %q, want the Bluetooth disable", commands)
	}

	// A later boot does no setup again (the linker step runs on every boot,
	// covered by TestAfterBootNextLinkerAlias).
	run()
	if count("svc bluetooth disable") != 1 {
		t.Errorf("the second boot ran the setup again: %q", commands)
	}

	// A failed Bluetooth disable leaves it uninitialized, for the next boot.
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(false)}); err != nil {
		t.Fatal(err)
	}
	failBluetooth = true
	run()
	if meta := m.Root.InstanceMeta(i); jsonTruthy(meta.Get("initialized")) {
		t.Error("initialized although the Bluetooth disable failed")
	}
}

// linkerBootFake answers the linker64 alias step's guest commands through adb.Client.Exec: a synthetic API 37
// linker comes from "pull", the mount is accepted and its hash verifies. noRoot makes the probe say su is not root.
type linkerBootFake struct {
	orig   []byte
	fix    string
	noRoot bool
	// badCheck: after the mount, the hash check answers neither the original nor the copy, so the step cannot tell
	// whether the mount is in effect.
	badCheck bool
	cmds     []string
}

// count is how many recorded commands contain sub.
func (f *linkerBootFake) count(sub string) int {
	n := 0
	for _, c := range f.cmds {
		if strings.Contains(c, sub) {
			n++
		}
	}
	return n
}

func (f *linkerBootFake) exec(_ context.Context, args []string, stdout, _ io.Writer) int {
	f.cmds = append(f.cmds, strings.Join(args, " "))
	rest := args
	for len(rest) >= 2 && (rest[0] == "-P" || rest[0] == "-s") {
		rest = rest[2:]
	}
	if len(rest) == 0 {
		return 0
	}
	if rest[0] == "shell" && len(rest) > 1 {
		cmd := strings.Join(rest[1:], " ")
		switch {
		case cmd == "svc bluetooth disable":
		case cmd == linkerProbeScript:
			uid := "0"
			if f.noRoot {
				uid = "2000"
			}
			fmt.Fprintf(stdout, "zygote=4321\nuid=%s\nnsenter=/system/bin/nsenter\n", uid)
		case cmd == linkerStateScript:
			fmt.Fprintf(stdout, "orig=%s\nalias=\n", guestpatch.SHA256Hex(f.orig))
		case cmd == linkerLabelCommand:
		case strings.Contains(cmd, " mount -o bind "):
		case strings.Contains(cmd, " -m -- sha256sum "):
			got := f.fix
			if f.badCheck {
				got = strings.Repeat("1", 64)
			}
			fmt.Fprintf(stdout, "%s  %s\n", got, linkerImagePath)
		}
		return 0
	}
	switch rest[0] {
	case "pull":
		if len(rest) == 3 {
			if err := os.WriteFile(rest[2], f.orig, 0o644); err != nil {
				return 1
			}
		}
	case "push":
	}
	return 0
}

// TestAfterBootNextLinkerAlias: a next instance mounts the linker64 symbol-name alias on every boot, not only the
// first one (a mount does not survive a reboot), and a failing step is only logged: the boot and the init record go
// on. An unconfirmed mount is different: it is carried to the start's interception and is not recorded as a
// finished initial setup.
func TestAfterBootNextLinkerAlias(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(r.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, r, spec)
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next, Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	orig := buildLinkerELF(t, api37Names...).data
	want, _, err := lnkfix.Patch(orig)
	if err != nil {
		t.Fatal(err)
	}
	f := &linkerBootFake{orig: orig, fix: guestpatch.SHA256Hex(want)}
	m.ADB.Exec = f.exec
	q := win.Process{PID: 4242, Created: 1234}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return q, true, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	run := func() afterBootResult {
		t.Helper()
		r, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	run()
	if n := f.count(" mount -o bind "); n != 1 {
		t.Fatalf("first boot: %d mount commands, want 1: %q", n, f.cmds)
	}
	if n := f.count(" -m -- sha256sum "); n != 1 {
		t.Errorf("first boot did not verify the mounted linker: %q", f.cmds)
	}
	run()
	if n := f.count(" mount -o bind "); n != 2 {
		t.Errorf("second boot: %d mount commands, want 2 (mounted again): %q", n, f.cmds)
	}
	// No root: the step logs it and gives up, the boot is still no failure.
	f.noRoot = true
	run()
	if n := f.count(" mount -o bind "); n != 2 {
		t.Errorf("failed step mounted anyway: %q", f.cmds)
	}
	// The mount was sent but the check could not confirm it: the result says so, so the start's interception does
	// not report the instance as ready, and a first-boot setup is not recorded as finished.
	f.noRoot = false
	f.badCheck = true
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(false)}); err != nil {
		t.Fatal(err)
	}
	if r := run(); !r.LinkerAliasUnknown {
		t.Error("an unconfirmed linker mount was not passed to the start's interception")
	}
	if n := f.count(" mount -o bind "); n != 3 {
		t.Errorf("unconfirmed step did not send the mount: %q", f.cmds)
	}
	if meta := m.Root.InstanceMeta(i); meta == nil || jsonTruthy(meta.Get("initialized")) {
		t.Errorf("an unconfirmed linker mount wrote the init as finished: %v", m.Root.InstanceMeta(i))
	}
}

// TestClassicBootNoLinkerAlias: the classic engine's image is API 34, so the
// linker step its after-boot path runs in 0a+ does nothing: a classic boot
// issues no linker command at all.
func TestClassicBootNoLinkerAlias(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	f := &linkerBootFake{orig: buildLinkerELF(t, api37Names...).data, fix: strings.Repeat("0", 64)}
	m.ADB.Exec = f.exec
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	if linkerAliasApplies(inst) {
		t.Fatal("the classic image must not get the linker step")
	}
	m.EnsureLinkerAlias(context.Background(), inst)
	if len(f.cmds) != 0 {
		t.Errorf("classic issued linker commands: %q", f.cmds)
	}
	// The classic boot path runs the same step inside 0a+. Run it with a
	// deadline: the later waits are not what this test is about, and the step
	// in question is among the first.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	q := win.Process{PID: 4242, Created: 1234}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return q, true, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	_, _ = m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{})
	if n := f.count("linker64.alias"); n != 0 {
		t.Errorf("classic boot issued linker commands: %q", f.cmds)
	}
}

// nextBootFake answers the guest commands of a new engine after-boot run and records them.
type nextBootFake struct {
	cmds       []string
	packages   []string // installed packages, for `pm list packages`
	fail       []string // a command containing one of these exits 1
	regionalID string   // the language request the regional helper acknowledges
	home       string   // the current HOME component; empty means the list launcher
}

func (f *nextBootFake) count(sub string) int {
	n := 0
	for _, c := range f.cmds {
		if strings.Contains(c, sub) {
			n++
		}
	}
	return n
}

func (f *nextBootFake) index(sub string) int {
	for k, c := range f.cmds {
		if strings.Contains(c, sub) {
			return k
		}
	}
	return -1
}

func (f *nextBootFake) exec(_ context.Context, args []string, stdout, _ io.Writer) int {
	// The hook gets the whole adb command line: drop the private server and serial.
	rest := args
	for len(rest) >= 2 && (rest[0] == "-P" || rest[0] == "-s") {
		rest = rest[2:]
	}
	cmd := strings.Join(rest, " ")
	f.cmds = append(f.cmds, cmd)
	for _, bad := range f.fail {
		if strings.Contains(cmd, bad) {
			return 1
		}
	}
	switch {
	case strings.HasPrefix(cmd, "install -r "):
		fmt.Fprintln(stdout, "Success")
	case strings.Contains(cmd, "pm list packages"):
		if strings.Contains(cmd, "--show-versioncode") {
			fmt.Fprintf(stdout, "package:%s versionCode:%d\n", lightLauncherPackage, root.LauncherVersionCode)
			break
		}
		listed := f.packages
		if at := strings.Index(cmd, "--user 0 "); at >= 0 {
			if filter := strings.TrimSpace(cmd[at+len("--user 0 "):]); filter != "" {
				listed = nil
				for _, pkg := range f.packages {
					if pkg == filter {
						listed = append(listed, pkg)
					}
				}
			}
		}
		for _, pkg := range listed {
			fmt.Fprintln(stdout, "package:"+pkg)
		}
	case strings.Contains(cmd, "set-home-activity"):
		f.home = lightLauncherHome
	case strings.Contains(cmd, "resolve-activity"):
		fmt.Fprintln(stdout, "priority=0")
		home := f.home
		if home == "" {
			home = lightLauncherHome
		}
		fmt.Fprintln(stdout, home)
	case strings.Contains(cmd, "pm uninstall --user 0"):
		fmt.Fprintln(stdout, "SAVED")
	case strings.Contains(cmd, "dumpsys SurfaceFlinger"):
		fmt.Fprintln(stdout, "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0")
	case strings.Contains(cmd, "dumpsys window displays"):
		fmt.Fprintln(stdout, "mDisplayRotation=ROTATION_0")
	case strings.Contains(cmd, "org.modavd.regional.Regional"):
		fmt.Fprintf(stdout, "applied=%s\nlanguage=zh-CN\ntime_zone=Asia/Shanghai\n", f.regionalID)
	}
	return 0
}

// nextBootInstance creates a new engine instance (files only) on its API 37 image.
func nextBootInstance(t *testing.T, m *Manager, req CreateRequest) *avd.Instance {
	t.Helper()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, m.Root, spec)
	i := 6
	req.Engine, req.Index, req.filesOnly = engine.Next, &i, true
	if _, err := m.Create(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

// writeNextLauncherAPK puts the list launcher's APK where the setup expects it.
func writeNextLauncherAPK(t *testing.T, m *Manager) {
	t.Helper()
	if err := os.MkdirAll(m.Root.ComponentsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.Root.LauncherAPK(), []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeRegionalReceipts writes the launch receipts the after-boot regional steps consume.
func writeRegionalReceipts(t *testing.T, m *Manager, i int) {
	t.Helper()
	s, err := m.readRegional(i)
	if err != nil || s == nil {
		t.Fatalf("regional settings: %+v, %v", s, err)
	}
	if s.LocaleRequest != nil {
		if err := os.WriteFile(m.localeBootPath(i), []byte(s.LocaleRequest.ID), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if s.TimeZoneRequest != "" {
		if err := os.WriteFile(m.zoneBootPath(i), []byte(s.TimeZoneRequest), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// fakeNextQemu makes afterBoot find a running qemu.
func fakeNextQemu(t *testing.T) {
	t.Helper()
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) {
		return win.Process{PID: 4242, Created: 1234}, true, nil
	}
	t.Cleanup(func() { afterBootFindQemu = saved })
}

// TestAfterBootNextFirstBootSteps: the first boot of a next instance disables only the preinstalled
// apps the image has, installs and selects the list launcher, removes Pixel, records the renderer,
// locks the orientation and applies the pending language and time zone, in that order. The init
// record has the classic launcher/renderer fields and no error.
func TestAfterBootNextFirstBootSteps(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("zh-CN"), TimeZone: textPtr("Asia/Shanghai")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	writeRegionalReceipts(t, m, i)
	s, err := m.readRegional(i)
	if err != nil || s == nil || s.LocaleRequest == nil {
		t.Fatalf("language request: %+v, %v", s, err)
	}
	f := &nextBootFake{
		packages:   []string{"com.google.android.youtube", "com.google.android.apps.maps", pixelLauncherPackage},
		regionalID: s.LocaleRequest.ID,
	}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := m.Root.InstanceMeta(i)
	if meta == nil || !jsonTruthy(meta.Get("initialized")) {
		t.Fatalf("not initialized: %v", meta)
	}
	if got, _ := meta.Get("launcher").Str(); got != lightLauncherPackage {
		t.Errorf("launcher = %q", got)
	}
	if got, _ := meta.Get("renderer").Str(); !strings.Contains(got, "GLES:") {
		t.Errorf("renderer = %q", got)
	}
	if items := meta.Get("initErrors").Items(); len(items) != 0 {
		t.Errorf("initErrors = %v", items)
	}
	if s, _ := m.readRegional(i); s.LocaleRequest != nil || s.TimeZoneRequest != "" {
		t.Errorf("regional request not acknowledged: %+v", s)
	}

	order := []string{
		"svc bluetooth disable",
		"pm disable-user --user 0 com.google.android.youtube",
		"install -r ",
		"set-home-activity",
		"wm user-rotation lock",
		"org.modavd.regional.Regional",
	}
	last := -1
	for _, sub := range order {
		at := f.index(sub)
		if at < 0 {
			t.Fatalf("missing %q in %q", sub, f.cmds)
		}
		if at <= last {
			t.Fatalf("%q out of order in %q", sub, f.cmds)
		}
		last = at
	}
	if n := f.count("pm disable-user --user 0 com.google.android.googlequicksearchbox"); n != 0 {
		t.Errorf("a package the image does not have was disabled: %q", f.cmds)
	}
	if n := f.count("pm disable-user --user 0 com.google.android.apps.maps"); n != 1 {
		t.Errorf("an installed package was not disabled once: %q", f.cmds)
	}
}

// TestAfterBootNextSecondBootChecks: an initialized instance does no first-boot work again, but the
// launcher is checked and the orientation policy runs.
func TestAfterBootNextSecondBootChecks(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	if err := m.writeInitMeta(i, true, lightLauncherPackage, "", false, nil); err != nil {
		t.Fatal(err)
	}
	f := &nextBootFake{packages: []string{pixelLauncherPackage}}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	if f.count("svc bluetooth disable") != 0 || f.count("install -r ") != 0 {
		t.Errorf("the second boot repeated the first-boot setup: %q", f.cmds)
	}
	if f.count("pm list packages --user 0 "+pixelLauncherPackage) != 1 {
		t.Errorf("the launcher was not checked: %q", f.cmds)
	}
	if f.count("wm user-rotation lock") != 1 {
		t.Errorf("the orientation policy did not run: %q", f.cmds)
	}
}

// TestAfterBootNextOldPreviewGetsLauncher: an instance initialized by the first new-engine version has no
// launcher record and still runs the stock launcher. The next launched boot installs the list launcher and
// keeps it initialized.
func TestAfterBootNextOldPreviewGetsLauncher(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	f := &nextBootFake{packages: []string{pixelLauncherPackage}, home: pixelLauncherPackage + "/.Launcher"}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := m.Root.InstanceMeta(i)
	if !jsonTruthy(meta.Get("initialized")) {
		t.Error("the catch-up unset initialized")
	}
	if got, _ := meta.Get("launcher").Str(); got != lightLauncherPackage {
		t.Errorf("launcher = %q after the catch-up", got)
	}
	for _, sub := range []string{"install -r ", "set-home-activity", "pm uninstall --user 0 " + pixelLauncherPackage} {
		if f.count(sub) == 0 {
			t.Errorf("missing %q in %q", sub, f.cmds)
		}
	}
}

// TestAfterBootNextOldPreviewKeepsChosenHome: an old preview instance has no launcher record, but an empty
// record does not mean the user still runs the stock launcher. A HOME the user chose, or one that cannot be
// read, is kept: only the stock launcher is migrated (as classic ensureListLauncher reads HOME first).
func TestAfterBootNextOldPreviewKeepsChosenHome(t *testing.T) {
	for _, tc := range []struct {
		name string
		home string
		fail []string
	}{
		{"user selected", "com.example.other/.Home", nil},
		{"unreadable", "", []string{"resolve-activity"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			ctx := context.Background()
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			writeNextLauncherAPK(t, m)
			if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
				t.Fatal(err)
			}
			f := &nextBootFake{packages: []string{pixelLauncherPackage}, home: tc.home, fail: tc.fail}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			for _, sub := range []string{"install -r ", "set-home-activity", "pm uninstall --user 0 "} {
				if f.count(sub) != 0 {
					t.Errorf("the kept HOME was changed (%q): %q", sub, f.cmds)
				}
			}
			if got, _ := m.Root.InstanceMeta(i).Get("launcher").Str(); got != "" {
				t.Errorf("launcher = %q after keeping the user's HOME", got)
			}
		})
	}
}

// TestAfterBootNextPixelRecordChecksHome: a first boot without the launcher APK records launcher=pixel. When the
// APK arrives with a later version, that record is no more proof than an empty one that the user still runs the
// stock launcher: a HOME the user chose (or one that cannot be read) is kept and the record stays, while the
// stock launcher is migrated as before.
func TestAfterBootNextPixelRecordChecksHome(t *testing.T) {
	for _, tc := range []struct {
		name    string
		home    string
		fail    []string
		migrate bool
	}{
		{"user selected", "com.example.other/.Home", nil, false},
		{"unreadable", "", []string{"resolve-activity"}, false},
		{"stock launcher", pixelLauncherPackage + "/.Launcher", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			ctx := context.Background()
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			writeNextLauncherAPK(t, m)
			if err := m.writeInitMeta(i, true, "pixel", "", false, nil); err != nil {
				t.Fatal(err)
			}
			f := &nextBootFake{packages: []string{pixelLauncherPackage}, home: tc.home, fail: tc.fail}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			want := "pixel"
			if tc.migrate {
				want = lightLauncherPackage
			}
			for _, sub := range []string{"install -r ", "set-home-activity", "pm uninstall --user 0 " + pixelLauncherPackage} {
				if n := f.count(sub); (n != 0) != tc.migrate {
					t.Errorf("%q ran %d times, migrate=%v: %q", sub, n, tc.migrate, f.cmds)
				}
			}
			if got, _ := m.Root.InstanceMeta(i).Get("launcher").Str(); got != want {
				t.Errorf("launcher = %q, want %q", got, want)
			}
		})
	}
}

// TestAfterBootNextFailuresDoNotStopBoot: a failed orientation and language step are recorded in
// initErrors and the boot still succeeds; the later step runs after the earlier failure.
func TestAfterBootNextFailuresDoNotStopBoot(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("zh-CN"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	writeRegionalReceipts(t, m, i)
	s, _ := m.readRegional(i)
	f := &nextBootFake{
		packages:   []string{pixelLauncherPackage},
		fail:       []string{"wm user-rotation lock", "org.modavd.regional.Regional"},
		regionalID: s.LocaleRequest.ID,
	}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatalf("a failed step stopped the boot: %v", err)
	}
	meta := m.Root.InstanceMeta(i)
	if jsonTruthy(meta.Get("initialized")) {
		t.Error("initialized although steps failed")
	}
	errorsText := ""
	for _, v := range meta.Get("initErrors").Items() {
		s, _ := v.Str()
		errorsText += s + "\n"
	}
	if !strings.Contains(errorsText, "方向") || !strings.Contains(errorsText, "语言") {
		t.Errorf("initErrors = %q", errorsText)
	}
	if f.index("wm user-rotation lock") > f.index("org.modavd.regional.Regional") {
		t.Errorf("the language step did not run after the failed orientation: %q", f.cmds)
	}
}

// TestRegionalLaunchPlanNext: a next launch carries -timezone and writes the language/time-zone
// receipts the after-boot steps consume; after the zone was applied, later launches keep the
// guest's zone (KeepGuestTimeZoneEnv).
func TestRegionalLaunchPlanNext(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	m.hostTimeZone = func() (string, error) { return "Asia/Shanghai", nil }
	inst := nextBootInstance(t, m, CreateRequest{})
	i := inst.Index
	plan := func() *launchPlan {
		t.Helper()
		in, err := m.instance(i)
		if err != nil {
			t.Fatal(err)
		}
		p, err := m.launchPlanFor(context.Background(), in, instsettings.Defaults(), 3072, false)
		if errs.CodeOf(err) == errs.Busy {
			t.Skipf("ports of instance %d in use on this machine: %v", i, err)
		}
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := plan()
	if !strings.Contains(" "+strings.Join(first.args, " ")+" ", " -timezone Asia/Shanghai ") {
		t.Fatalf("first launch arguments: %v", first.args)
	}
	for _, path := range []string{m.localeBootPath(i), m.zoneBootPath(i)} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("missing boot receipt %s: %v", path, err)
		}
	}
	if v, ok := lastEnv(mustEmulatorEnv(t, m, engine.Next, i, r.ShaderCacheDir(), first.env...), KeepGuestTimeZoneEnv); ok {
		t.Fatalf("the launch that sets the zone kept the guest's: %q", v)
	}
	if err := m.applyZoneOnce(i, setupLaunched); err != nil {
		t.Fatal(err)
	}
	second := plan()
	if !strings.Contains(" "+strings.Join(second.args, " ")+" ", " -timezone Asia/Shanghai ") {
		t.Fatalf("later launch arguments: %v", second.args)
	}
	if v, ok := lastEnv(mustEmulatorEnv(t, m, engine.Next, i, r.ShaderCacheDir(), second.env...), KeepGuestTimeZoneEnv); !ok || v != "1" {
		t.Fatalf("a later launch does not keep the guest's zone: %q %v", v, ok)
	}
}

// TestParseGuestRegionalUnsetValues: getprop prints "" and settings prints "null" for unset values;
// neither is a language, and an unset time zone keeps the language that was read.
func TestParseGuestRegionalUnsetValues(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		want      *RegionalGuest
	}{
		{"empty language fails", "language=\ntime_zone=Asia/Tokyo\n", nil},
		{"null language fails", "language=null\ntime_zone=Asia/Tokyo\n", nil},
		{"null time zone keeps language", "language=ja-JP\ntime_zone=null\n", &RegionalGuest{Language: "ja-JP"}},
		{"empty time zone keeps language", "language=ja-JP\ntime_zone=\n", &RegionalGuest{Language: "ja-JP"}},
		{"locale list takes the first", "language=zh-CN,en-US\ntime_zone=Asia/Shanghai\n", &RegionalGuest{Language: "zh-CN", TimeZone: "Asia/Shanghai"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, msg := parseGuestRegional(tc.out)
			if tc.want == nil {
				if got != nil || msg == "" {
					t.Fatalf("accepted as %+v (%q)", got, msg)
				}
				return
			}
			if got == nil || *got != *tc.want || msg != "" {
				t.Fatalf("got %+v (%q), want %+v", got, msg, tc.want)
			}
		})
	}
}
