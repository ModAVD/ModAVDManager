//go:build windows

package emu

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// TestBootComponentChecksUseInstanceEngine: a root with only the API 37 image
// and the new engine's launcher passes the new engine's component check and
// misses the classic one (API 34 image, classic emulator). The same list feeds
// prepareLaunch's missing check and the components item of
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
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "emulator", spec.Dir, spec.Launcher), "new engine launcher")
	if err := os.MkdirAll(filepath.Join(r.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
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
	if err := os.Remove(filepath.Join(r.RuntimeSDK(), "emulator", spec.Dir, spec.Launcher)); err != nil {
		t.Fatal(err)
	}
	if missing := missingFor(r, engine.Next); !slices.Contains(missing, root.EmulatorName) {
		t.Errorf("new engine without launcher: missing %v, want %q", missing, root.EmulatorName)
	}
}
