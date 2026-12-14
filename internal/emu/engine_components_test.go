//go:build windows

package emu

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// writeNextEngine lays out the new engine as the real package has it (launcher
// at the top, qemu under bin\), plus properties and a matching marker.
func writeNextEngine(t *testing.T, r *root.Root, spec engine.Spec) string {
	t.Helper()
	dir := filepath.Join(r.RuntimeSDK(), "emulator", spec.Dir)
	qemuRel := filepath.ToSlash(filepath.Join(spec.QemuDir, spec.Qemu))
	layout := testutil.WriteNextEngine(t, dir, spec.Launcher, qemuRel)
	marker, err := json.Marshal(root.EngineMarker{Version: "0.50.1", BaseCommit: "0123456789abcdef",
		SHA256: map[string]string{spec.Launcher: layout.LauncherHash, qemuRel: layout.QemuHash}})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, root.EngineMarkerFile), string(marker))
	return dir
}

// TestBootComponentChecksUseInstanceEngine: a root with only the API 37 image
// and the new engine's marked launcher passes the new engine's component check
// and misses the classic one (API 34 image, classic emulator). The same list
// feeds prepareLaunch's missing check and the components item of
// precheckBeforeLaunch.
func TestBootComponentChecksUseInstanceEngine(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeNextEngine(t, r, spec)
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "platform-tools", "adb.exe"), "MZ")
	img := filepath.Join(r.RuntimeSDK(), spec.ImageSysdir)
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(img, f), "x")
	}

	if missing := missingFor(r, engine.Next); len(missing) != 0 {
		t.Errorf("new engine: missing %v, want nothing", missing)
	}
	classic := missingFor(r, engine.Classic)
	for _, name := range []string{root.EmulatorName, root.SystemImageName} {
		if !slices.Contains(classic, name) {
			t.Errorf("classic: missing %v, want %q", classic, name)
		}
	}

	// The precheck's components item judges the same lists.
	nextItem := componentsItem(componentsFor(r, engine.Next), func([]string) string { return "" })
	if nextItem.OK == nil || !*nextItem.OK {
		t.Errorf("new engine components item: %+v", nextItem)
	}
	classicItem := componentsItem(componentsFor(r, engine.Classic), func([]string) string { return "" })
	if classicItem.OK == nil || *classicItem.OK {
		t.Errorf("classic components item: %+v", classicItem)
	}

	// Without its launcher the new engine reports it too.
	dir := r.EngineEmulatorDir()
	if err := os.Remove(filepath.Join(dir, spec.Launcher)); err != nil {
		t.Fatal(err)
	}
	if missing := missingFor(r, engine.Next); !slices.Contains(missing, root.EmulatorName) {
		t.Errorf("new engine without launcher: missing %v, want %q", missing, root.EmulatorName)
	}
}

// TestComponentChecksDoNotCrossEngines: a missing classic image never makes a
// complete new engine look incomplete, and a missing API 37 image never
// changes what a classic instance's create / start check sees.
func TestComponentChecksDoNotCrossEngines(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeNextEngine(t, r, spec)
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "platform-tools", "adb.exe"), "MZ")
	nextImg := filepath.Join(r.RuntimeSDK(), spec.ImageSysdir)
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(nextImg, f), "x")
	}
	classicImg := filepath.Join(r.RuntimeSDK(), root.CurrentPlatform().SystemImageDir)
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(classicImg, f), "x")
	}

	nextBefore := missingFor(r, engine.Next)
	if len(nextBefore) != 0 {
		t.Fatalf("new engine complete root misses %v", nextBefore)
	}
	classicBefore := missingFor(r, engine.Classic)
	// only the classic image goes: the new engine's list does not change
	if err := os.RemoveAll(classicImg); err != nil {
		t.Fatal(err)
	}
	if nextAfter := missingFor(r, engine.Next); !slices.Equal(nextBefore, nextAfter) {
		t.Errorf("classic image missing changed the new engine's list: %v -> %v", nextBefore, nextAfter)
	}
	if m := missingFor(r, engine.Classic); !slices.Contains(m, root.SystemImageName) {
		t.Errorf("classic misses %v, want %q", m, root.SystemImageName)
	}
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(classicImg, f), "x")
	}

	classicBefore = missingFor(r, engine.Classic)
	// only the API 37 image goes: the classic list (create / start precheck) does not change
	if err := os.RemoveAll(nextImg); err != nil {
		t.Fatal(err)
	}
	if classicAfter := missingFor(r, engine.Classic); !slices.Equal(classicBefore, classicAfter) {
		t.Errorf("API 37 image missing changed the classic list: %v -> %v", classicBefore, classicAfter)
	}
	nextMissing := missingFor(r, engine.Next)
	if !slices.Contains(nextMissing, root.NextSystemImageName) || slices.Contains(nextMissing, root.SystemImageName) {
		t.Errorf("new engine misses %v, want only %q", nextMissing, root.NextSystemImageName)
	}
	e := r.MissingErrorFor(root.NextEngineName, nextMissing)
	if strings.Contains(e.Advice, root.FetchComponentsAdvice) || !strings.Contains(e.Advice, "components fetch --engine next") {
		t.Errorf("new engine advice goes to the classic fetch: %q", e.Advice)
	}
}

// TestEngineChecksPerInstanceEngine: the page's boot gate (CheckResult.engine_checks)
// is each engine's own: with only the API 37 image and the new engine installed, the
// new engine is ready while the classic one is not (its API 34 image and emulator are
// missing), so a new-engine card is not blocked by the classic check.
func TestEngineChecksPerInstanceEngine(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeNextEngine(t, r, spec)
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "platform-tools", "adb.exe"), "MZ")
	img := filepath.Join(r.RuntimeSDK(), spec.ImageSysdir)
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(img, f), "x")
	}
	m := &Manager{Root: r}
	common := []CheckItem{{ID: "path", OK: checkOK(true), Blocking: true}}
	byKind := map[string]EngineCheck{}
	for _, c := range m.engineChecks(common, nil) {
		byKind[c.Kind] = c
	}
	if !byKind[string(engine.Next)].Ready {
		t.Errorf("new engine gate: %+v", byKind[string(engine.Next)])
	}
	classic := byKind[string(engine.Classic)]
	if classic.Ready {
		t.Errorf("classic gate passes without its image and emulator: %+v", classic)
	}
	for _, id := range []string{"emulator", "system-image"} {
		if !slices.Contains(classic.Missing, id) {
			t.Errorf("classic missing %v, want %q", classic.Missing, id)
		}
	}
}

// writeBootableEngines lays out a root where both engines' boot checks pass:
// each engine's launcher, image and adb.
func writeBootableEngines(t *testing.T, r *root.Root, spec engine.Spec) {
	t.Helper()
	writeNextEngine(t, r, spec)
	p := root.CurrentPlatform()
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "platform-tools", p.ADB), "MZ")
	for _, dir := range []string{
		filepath.Join(r.RuntimeSDK(), p.SystemImageDir),
		filepath.Join(r.RuntimeSDK(), spec.ImageSysdir),
	} {
		for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
			writeTestFile(t, filepath.Join(dir, f), "x")
		}
	}
	emuDir := filepath.Join(r.RuntimeSDK(), "emulator")
	writeTestFile(t, filepath.Join(emuDir, p.Emulator), "MZ")
	writeTestFile(t, filepath.Join(emuDir, "qemu", p.QemuDir, p.QEMU), "MZ")
	// the classic engine counts as our build when its headless qemu carries the mark
	writeTestFile(t, filepath.Join(emuDir, "qemu", p.QemuDir, p.QEMUHeadless), root.SelfBuiltMark)
	writeTestFile(t, filepath.Join(emuDir, root.EngineProps), "Pkg.Revision=1.2.3\nPkg.BuildId=mas-99\n")
}

// TestEngineChecksAccelerationPerEngine: the acceleration item is each engine's
// own probe result. Only the engine whose launcher failed is blocked, and two
// successful probes block neither.
func TestEngineChecksAccelerationPerEngine(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeBootableEngines(t, r, spec)
	m := &Manager{Root: r}
	common := []CheckItem{{ID: "path", OK: checkOK(true), Blocking: true}}
	okAccel := CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(true), Blocking: true}
	classicBad := CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(false), Blocking: true, Reason: "经典启动器超时"}
	nextBad := CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(false), Blocking: true, Reason: "新引擎启动器超时"}
	cases := []struct {
		name                  string
		classic, next         CheckItem
		wantClassic, wantNext bool
	}{
		{"classic fails, next passes", classicBad, okAccel, false, true},
		{"classic passes, next fails", okAccel, nextBad, true, false},
		{"both pass", okAccel, okAccel, true, true},
	}
	for _, c := range cases {
		byKind := map[string]EngineCheck{}
		for _, e := range m.engineChecks(common, map[engine.Kind]CheckItem{engine.Classic: c.classic, engine.Next: c.next}) {
			byKind[e.Kind] = e
		}
		for kind, want := range map[string]bool{string(engine.Classic): c.wantClassic, string(engine.Next): c.wantNext} {
			if got := byKind[kind].Ready; got != want {
				t.Errorf("%s: %s ready = %v, want %v (%+v)", c.name, kind, got, want, byKind[kind])
			}
		}
	}
}

// TestRootInfoShowsNextEngineVersion: status (list / info) carries the new
// engine's version when it is installed, and the classic fields stay as they
// are; without it the JSON has no new fields.
func TestRootInfoShowsNextEngineVersion(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "emulator", root.CurrentPlatform().Emulator), "classic")
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "emulator", root.EngineProps), "Pkg.Revision=1.2.3\nPkg.BuildId=mas-35\n")
	m := &Manager{Root: r}
	classic := m.RootInfo()
	if classic.Version != "0.35.0" || classic.NextVersion != "" || classic.NextBuildID != "" {
		t.Fatalf("classic root info: %+v", classic)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeNextEngine(t, r, spec)
	info := m.RootInfo()
	if info.Version != classic.Version || info.BuildID != classic.BuildID ||
		info.NextVersion != "0.50.1" || info.NextBuildID != "0.50.1" {
		t.Fatalf("next root info: %+v (classic was %+v)", info, classic)
	}
}

// TestPrecheckEmulatorItemUsesInstanceEngine: the emulator-version item reads
// the new engine's directory and marker, not the classic launcher's version.
func TestPrecheckEmulatorItemUsesInstanceEngine(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "emulator", root.CurrentPlatform().Emulator), "classic")
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "emulator", root.EngineProps), "Pkg.Revision=1.2.3\nPkg.BuildId=mas-99\n")
	writeNextEngine(t, r, spec)

	m := &Manager{Root: r}
	item := platformEmulatorItem(m.emulatorFactsFor(engine.Next))
	if item.OK == nil || !*item.OK {
		t.Fatalf("new engine item: %+v", item)
	}
	if !strings.Contains(item.Reason, "37.9.9") || strings.Contains(item.Reason, "1.2.3") {
		t.Fatalf("the new engine's item reads the classic version: %q", item.Reason)
	}
	classic := platformEmulatorItem(m.emulatorFactsFor(engine.Classic))
	if classic.OK == nil || *classic.OK {
		t.Fatalf("classic item: %+v", classic)
	}
}
