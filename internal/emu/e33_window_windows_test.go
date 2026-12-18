//go:build windows

package emu

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

func e33LayoutDeclaration(t *testing.T, r *root.Root, classic bool) {
	t.Helper()
	files := map[string]any{
		"sdk/emulator/engine-next/emulator.exe": map[string]any{"size": 1},
	}
	if classic {
		files["sdk/emulator/emulator.exe"] = map[string]any{"size": 1}
	}
	m := map[string]any{
		"schema": 1, "window": map[string]string{"file": root.StandaloneWindowExe},
		"version": "1.0.0", "engine_next": map[string]string{"version": "0.50.1", "base_commit": "0123456789abcdef"}, "files": files,
	}
	if classic {
		m["build"] = 99
	}
	manifest, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, r.ManifestPath(), string(manifest))
}

func e33FakeWindow(t *testing.T, dir string, standalone bool) {
	t.Helper()
	for _, name := range (root.WindowLayout{Standalone: standalone}).RequiredFiles() {
		writeTestFile(t, filepath.Join(dir, filepath.FromSlash(name)), "fixture file")
	}
}

func e33RemoveClassicFixture(t *testing.T, r *root.Root) {
	t.Helper()
	p := root.CurrentPlatform()
	for _, rel := range []string{p.Emulator, "source.properties", filepath.Join("qemu", p.QemuDir, p.QEMU), filepath.Join("qemu", p.QemuDir, p.QEMUHeadless)} {
		if err := os.Remove(filepath.Join(r.RuntimeSDK(), "emulator", rel)); err != nil {
			t.Fatal(err)
		}
	}
}

func e33ReportComponents(t *testing.T, items []ComponentStatus, image string, window bool) {
	t.Helper()
	got := map[string]ComponentStatus{}
	for _, c := range items {
		got[c.ID] = c
	}
	if c := got["system-image"]; !c.Installed || c.Name != image {
		t.Errorf("installed system image: %+v", c)
	}
	if c, ok := got["window"]; window && (!ok || !c.Optional || !c.Installed) {
		t.Errorf("optional installed window: %+v", c)
	}
}

func TestE33RootCheckWindowLayouts(t *testing.T) {
	t.Run("classic system image and legacy window", func(t *testing.T) {
		m := imageChoiceManager(t, true, true, true)
		r := m.Root
		legacy := filepath.Join(r.RuntimeSDK(), "emulator")
		e33FakeWindow(t, legacy, false)
		c := runImageCheck(t, m)
		e33ReportComponents(t, c.res.Components, root.NextSystemImageName, false)
		e33ReportComponents(t, ComponentStatuses(r.EngineComponents(root.NextEngineName)), root.NextSystemImageName, true)
		if it := c.byID["emulator"]; it.OK == nil || !*it.OK {
			t.Fatalf("classic engine check: %+v", it)
		}
		if w := windowrec.Exe(r); w != filepath.Join(legacy, root.WindowProgramName) || windowProgramProblem(r) != nil {
			t.Fatalf("legacy window selection: %q, %v", w, windowProgramProblem(r))
		}
	})
	t.Run("Next only with standalone window", func(t *testing.T) {
		m := imageChoiceManager(t, false, true, true)
		r := m.Root
		e33RemoveClassicFixture(t, r)
		e33LayoutDeclaration(t, r, false)
		dir := filepath.Join(r.RuntimeSDK(), "emulator", root.StandaloneWindowDir)
		e33FakeWindow(t, dir, true)
		c := runImageCheck(t, m)
		e33ReportComponents(t, c.res.Components, root.NextSystemImageName, true)
		for _, id := range []string{"components", "emulator", "acceleration"} {
			if it := c.byID[id]; it.OK == nil || !*it.OK {
				t.Errorf("Next only check %s: %+v", id, it)
			}
		}
		if si := c.res.SystemImage; si == nil || si.Choice || len(si.Images) != 1 || !si.Images[0].Installed || si.Images[0].Kind != root.NextEngineName {
			t.Errorf("Next only system image: %+v", si)
		}
		if e := c.byKind[root.ClassicEngineName]; e.Ready {
			t.Errorf("classic should still be unavailable: %+v", e)
		}
		for _, k := range []engine.Kind{engine.Next, engine.Classic} {
			// Same required-component preflight used by prepareLaunch (the
			// create setup boot), without host-dependent probes or any boot.
			it := componentsItem(componentsFor(r, k), func(missing []string) string { return m.missingAdviceFor(k, missing) })
			if it.OK == nil || *it.OK != (k == engine.Next) {
				t.Errorf("create setup preflight %s: %+v", k, it)
			}
		}
		l, err := m.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if c.res.Version != "1.0.0" || l.Version != c.res.Version || c.res.BuildID != "" ||
			c.res.NextBuildID != "0.50.1" || l.NextBuildID != c.res.NextBuildID {
			t.Fatalf("pure Next root metadata: check=%+v list=%+v", c.res.RootInfo, l.RootInfo)
		}
		if w := windowrec.Exe(r); w != filepath.Join(dir, root.WindowProgramName) || windowProgramProblem(r) != nil {
			t.Fatalf("standalone window selection: %q, %v", w, windowProgramProblem(r))
		}
		env := strings.Join(windowProgramRuntimeEnv(r, []string{"PATH=C:\\Windows"}), "\n")
		if !strings.Contains(env, "PATH="+dir+";") || !strings.Contains(env, "QT_PLUGIN_PATH="+filepath.Join(dir, "lib64", "qt", "plugins")) {
			t.Fatalf("window environment does not use its runtime: %s", env)
		}
		plugin := "lib64/qt/plugins/platforms/qwindowsAndroidEmu.dll"
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(plugin))); err != nil {
			t.Fatal(err)
		}
		c = runImageCheck(t, m)
		it := c.byID["components"]
		if err := windowProgramProblem(r); it.OK == nil || !*it.OK || err == nil || !strings.Contains(err.Error(), "qwindowsAndroidEmu.dll") {
			t.Fatalf("missing window must not block headless but must be diagnosed: %+v", c.res)
		}
		for _, item := range c.res.Components {
			if item.ID == "window" && item.Installed {
				t.Errorf("incomplete window shown as installed: %+v", item)
			}
		}
	})
	t.Run("leftover classic image cannot satisfy Next only", func(t *testing.T) {
		m := imageChoiceManager(t, true, false, true)
		e33RemoveClassicFixture(t, m.Root)
		e33LayoutDeclaration(t, m.Root, false)
		c := runImageCheck(t, m)
		it := c.byID["components"]
		if it.OK == nil || *it.OK || !strings.Contains(it.Reason, root.NextSystemImageName) || !strings.Contains(it.Advice, "--engine next") {
			t.Errorf("missing Next image: %+v", it)
		}
	})
	t.Run("dual package preserves the Classic-backed version", func(t *testing.T) {
		r := imageChoiceManager(t, true, true, true).Root
		writeTestFile(t, r.ManifestPath(), "{\"version\":\"1.0.0\",\"build\":99}")
		before := r.VersionText()
		maj, min, patch, ok := r.InstalledVersion()
		if before != "1.0.0" || maj != 1 || min != 0 || patch != 0 || !ok {
			t.Fatalf("invalid baseline: %q, %d.%d.%d, %t", before, maj, min, patch, ok)
		}
		e33LayoutDeclaration(t, r, true)
		a, b, c, ok := r.InstalledVersion()
		if r.NextOnlyPackage() || r.VersionText() != before || !ok || a != maj || b != min || c != patch {
			t.Fatalf("dual package changed version: %q / %d.%d.%d (%t)", r.VersionText(), a, b, c, ok)
		}
	})
	t.Run("declared but entirely missing standalone window never borrows legacy", func(t *testing.T) {
		m := imageChoiceManager(t, true, false, true)
		r := m.Root
		legacy := filepath.Join(r.RuntimeSDK(), "emulator")
		e33FakeWindow(t, legacy, false)
		e33LayoutDeclaration(t, r, true)
		want := filepath.Join(legacy, root.StandaloneWindowDir, root.WindowProgramName)
		if got, err := windowrec.Exe(r), windowProgramProblem(r); got != want || err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("missing new layout must not fall through: %q, %v", got, err)
		}
		c := runImageCheck(t, m)
		if it := c.byID["emulator"]; it.OK == nil || !*it.OK {
			t.Fatalf("a dual package still checks the classic engine normally: %+v", it)
		}
	})
}

// A reused earlier engine is valid; an incomplete engine or contradictory
// declaration cannot report the package as already installed to the updater.
func TestNextOnlyInstalledVersion(t *testing.T) {
	for _, tc := range []struct {
		name, version, engineVersion, baseCommit string
		badEngine                                string
		want                                     string
	}{
		{"older verified engine", "1.0.0", "0.50.1", "0123456789ABCDEF", "", "1.0.0"},
		{"changed launcher", "1.0.0", "0.50.1", "0123456789abcdef", "changed", ""},
		{"declared but missing engine check", "1.0.0", "0.50.1", "0123456789abcdef", "missing", ""},
		{"nonmatching base", "1.0.0", "0.50.1", "fdeeddccbb009988", "", ""},
		{"nonmatching build", "1.0.0", "0.50.2", "0123456789abcdef", "", ""},
		{"engine newer than package", "0.50.0", "0.50.1", "0123456789abcdef", "", ""},
		{"invalid package version", "latest", "0.50.1", "0123456789abcdef", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := imageChoiceManager(t, false, true, true)
			r := m.Root
			e33RemoveClassicFixture(t, r)
			e33LayoutDeclaration(t, r, false)
			var manifest map[string]any
			b, err := os.ReadFile(r.ManifestPath())
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(b, &manifest); err != nil {
				t.Fatal(err)
			}
			manifest["version"] = tc.version
			manifest["engine_next"] = map[string]string{"version": tc.engineVersion, "base_commit": tc.baseCommit}
			b, err = json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, r.ManifestPath(), string(b))
			switch tc.badEngine {
			case "missing":
				if err := os.Remove(filepath.Join(r.EngineEmulatorDir(), root.NextEngineCheck)); err != nil {
					t.Fatal(err)
				}
			case "changed":
				writeTestFile(t, filepath.Join(r.EngineEmulatorDir(), root.NextEngineLauncher), "mismatching fixture launcher")
			}
			if !r.NextOnlyPackage() {
				t.Fatal("the layout / declared package type should not depend on its health")
			}
			if got := r.VersionText(); got != tc.want {
				t.Errorf("VersionText = %q, want %q", got, tc.want)
			}
			if maj, min, patch, ok := r.InstalledVersion(); ok != (tc.want != "") || ok && (maj != 1 || min != 0 || patch != 0) {
				t.Errorf("InstalledVersion = %d.%d.%d, %t, want %q", maj, min, patch, ok, tc.want)
			}
		})
	}
}
