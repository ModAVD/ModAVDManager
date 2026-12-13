//go:build windows

package root

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// nextEngine lays out the new engine's two key files (and, with marker, a
// marker whose hashes match them) under r's SDK.
func nextEngine(t *testing.T, r *Root, marker bool) string {
	t.Helper()
	dir := r.EngineEmulatorDir()
	launcher := []byte("new engine launcher")
	qemu := []byte("new engine qemu")
	writeFile(t, filepath.Join(dir, nextLauncher), launcher)
	writeFile(t, filepath.Join(dir, nextQemu), qemu)
	writeFile(t, filepath.Join(dir, EngineProps), []byte("Pkg.Revision=37.9.9\n"))
	if marker {
		writeEngineMarker(t, dir, "0.50.1", map[string]string{
			nextLauncher: sum256(launcher),
			nextQemu:     sum256(qemu),
		})
	}
	return dir
}

func sum256(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func writeEngineMarker(t *testing.T, dir, version string, hashes map[string]string) {
	t.Helper()
	b, err := json.Marshal(EngineMarker{Version: version, BaseCommit: "0123456789abcdef", SHA256: hashes})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, EngineMarkerFile), b)
}

// api37 lays out the new engine's system image key files.
func api37(t *testing.T, r *Root) string {
	t.Helper()
	dir := filepath.Join(r.RuntimeSDK(), nextSystemImageTarget())
	for _, f := range systemImageFiles() {
		writeFile(t, filepath.Join(dir, f), []byte("x"))
	}
	writeFile(t, filepath.Join(dir, "source.properties"), []byte("Pkg.Revision=7\n"))
	return dir
}

// TestEngineComponentsThreeRoots: the classic list is unchanged in every root;
// the new engine's list reports its own engine and the API 37 image, and only
// those.
func TestEngineComponentsThreeRoots(t *testing.T) {
	t.Run("classic only", func(t *testing.T) {
		r := newRoot(t)
		fakeSDK(t, r.SDK(), "mas-35", true)
		classic := r.Components()
		if !classic[1].Installed || !classic[2].Installed {
			t.Fatalf("classic root: %+v", classic)
		}
		next := r.EngineComponents(NextEngineName)
		if next[1].Installed || next[2].Installed {
			t.Errorf("the new engine is installed in a classic-only root: %+v", next)
		}
		if !reflect.DeepEqual(r.MissingFor(ClassicEngineName), r.Missing()) {
			t.Errorf("classic MissingFor is not Missing")
		}
		missing := r.MissingFor(NextEngineName)
		if !containsString(missing, EmulatorName) || !containsString(missing, NextSystemImageName) {
			t.Errorf("new engine missing %v", missing)
		}
	})

	t.Run("both", func(t *testing.T) {
		r := newRoot(t)
		fakeSDK(t, r.SDK(), "mas-35", true)
		before := r.Components()
		nextEngine(t, r, true)
		api37(t, r)
		if after := r.Components(); !reflect.DeepEqual(before, after) {
			t.Errorf("classic list changed by the new engine:\n before %+v\n after  %+v", before, after)
		}
		next := r.EngineComponents(NextEngineName)
		for _, c := range next[:3] {
			if !c.Installed {
				t.Errorf("%s not installed with both engines: %+v", c.ID, c)
			}
		}
		if m := r.MissingFor(NextEngineName); len(m) != 0 {
			t.Errorf("new engine missing %v", m)
		}
		if !reflect.DeepEqual(r.EngineComponents(ClassicEngineName), before) {
			t.Errorf("EngineComponents(classic) is not Components()")
		}
	})

	t.Run("next files missing", func(t *testing.T) {
		r := newRoot(t)
		fakeSDK(t, r.SDK(), "mas-35", true)
		dir := nextEngine(t, r, true)
		if err := os.Remove(filepath.Join(dir, nextQemu)); err != nil {
			t.Fatal(err)
		}
		img := api37(t, r)
		if err := os.Remove(filepath.Join(img, "system.img")); err != nil {
			t.Fatal(err)
		}
		next := r.EngineComponents(NextEngineName)
		if next[1].Installed {
			t.Errorf("emulator installed without its qemu: %+v", next[1])
		}
		if next[2].Installed {
			t.Errorf("image installed without system.img: %+v", next[2])
		}
		missing := r.MissingFor(NextEngineName)
		if !containsString(missing, EmulatorName) || !containsString(missing, NextSystemImageName) {
			t.Errorf("missing %v", missing)
		}
	})
}

// TestNextSelfBuiltMarker: the four cases - matching, no marker, broken
// marker, hash mismatch - are told apart and only the first counts.
func TestNextSelfBuiltMarker(t *testing.T) {
	r := newRoot(t)
	dir := nextEngine(t, r, false)
	if ok, _ := r.EmulatorSelfBuiltFor(NextEngineName); ok {
		t.Fatal("no marker counted as self-built")
	}
	if _, state := ReadEngineMarker(dir); state != EngineMarkerMissing || !strings.Contains(state.Problem(), "不在") {
		t.Fatalf("no marker: %s %q", state, state.Problem())
	}

	writeFile(t, filepath.Join(dir, EngineMarkerFile), []byte("{not json"))
	if ok, why := r.EmulatorSelfBuiltFor(NextEngineName); ok || !strings.Contains(why, "内容不对") {
		t.Fatalf("broken marker: %v %q", ok, why)
	}

	writeEngineMarker(t, dir, "0.50.1", map[string]string{nextLauncher: strings.Repeat("0", 64)})
	if ok, why := r.EmulatorSelfBuiltFor(NextEngineName); ok || !strings.Contains(why, "不一致") {
		t.Fatalf("mismatched hash: %v %q", ok, why)
	}

	writeEngineMarker(t, dir, "0.50.1", map[string]string{
		nextLauncher: sum256([]byte("new engine launcher")),
		nextQemu:     sum256([]byte("new engine qemu")),
	})
	if ok, why := r.EmulatorSelfBuiltFor(NextEngineName); !ok || why != "" {
		t.Fatalf("matching marker: %v %q", ok, why)
	}
	if b, ok := r.EmulatorBuildFor(NextEngineName); !ok || b.VersionText() != "0.50.1" {
		t.Errorf("marker build = %v %v", b, ok)
	}

	// A marker that does not name the launcher is not a marker for this engine.
	writeEngineMarker(t, dir, "0.50.1", map[string]string{nextQemu: sum256([]byte("new engine qemu"))})
	if _, state := ReadEngineMarker(dir); state != EngineMarkerInvalid {
		t.Fatalf("marker without the launcher: %s", state)
	}
}
