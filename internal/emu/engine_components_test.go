//go:build windows

package emu

import (
	"crypto/sha256"
	"encoding/hex"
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

func emuSum256(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// writeNextEngine lays out the new engine's launcher, qemu, properties and a
// matching marker.
func writeNextEngine(t *testing.T, r *root.Root, spec engine.Spec) string {
	t.Helper()
	dir := filepath.Join(r.RuntimeSDK(), "emulator", spec.Dir)
	launcher := []byte("new engine launcher")
	qemu := []byte("new engine qemu")
	writeTestFile(t, filepath.Join(dir, spec.Launcher), string(launcher))
	writeTestFile(t, filepath.Join(dir, spec.Qemu), string(qemu))
	writeTestFile(t, filepath.Join(dir, root.EngineProps), "Pkg.Revision=37.9.9\n")
	marker, err := json.Marshal(root.EngineMarker{Version: "0.50.1", BaseCommit: "0123456789abcdef",
		SHA256: map[string]string{spec.Launcher: emuSum256(launcher), spec.Qemu: emuSum256(qemu)}})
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
