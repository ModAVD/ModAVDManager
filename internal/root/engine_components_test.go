//go:build windows

package root

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/testutil"
)

// nextEngine lays out the new engine as the real package has it (launcher at
// the top, qemu under bin\) and, with marker, a marker whose hashes match.
func nextEngine(t *testing.T, r *Root, marker bool) string {
	t.Helper()
	dir := r.EngineEmulatorDir()
	layout := testutil.WriteNextEngine(t, dir, NextEngineLauncher, NextEngineQemuRel)
	if marker {
		writeEngineMarker(t, dir, "0.50.1", map[string]string{
			NextEngineLauncher: layout.LauncherHash,
			NextEngineQemuRel:  layout.QemuHash,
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

func TestNextBalloonSupported(t *testing.T) {
	r := newRoot(t)
	dir := nextEngine(t, r, false)
	qemu := filepath.Join(dir, NextEngineQemuDir, NextEngineQemu)
	launcher, err := os.ReadFile(filepath.Join(dir, NextEngineLauncher))
	if err != nil {
		t.Fatal(err)
	}
	write := func(version string, exe []byte) {
		t.Helper()
		writeFile(t, qemu, exe)
		writeEngineMarker(t, dir, version, map[string]string{
			NextEngineLauncher: sum256(launcher), NextEngineQemuRel: sum256(exe),
		})
	}
	patched := []byte("MZ modavd:win32-balloon-report-v1: %lu bytes reported")
	writeFile(t, qemu, patched)
	if r.NextBalloonSupported() {
		t.Fatal("no engine marker")
	}
	unpatched := []byte("MZ free-page-reporting MADVISE not available")
	write("9.9.9", unpatched)
	if r.NextBalloonSupported() {
		t.Fatal("version and the upstream property are not evidence of the patch")
	}
	writeFile(t, qemu, patched)
	if r.NextBalloonSupported() {
		t.Fatal("marker hash mismatch")
	}
	write("dev", patched)
	if HasSelfBuiltMark(qemu) || !r.NextBalloonSupported() {
		t.Fatal("the verified patch must be detected independently of the classic mark")
	}
	fi, err := os.Stat(qemu)
	if err != nil {
		t.Fatal(err)
	}
	write("dev", bytes.Repeat([]byte("x"), len(patched)))
	if err := os.Chtimes(qemu, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if r.NextBalloonSupported() {
		t.Fatal("a replacement with the same timestamp and length reused the old capability")
	}
}

// api37 lays out the new engine's system image key files.
func api37(t *testing.T, r *Root) string {
	t.Helper()
	dir := filepath.Join(r.RuntimeSDK(), NextSystemImageTarget())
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
		if err := os.Remove(filepath.Join(dir, NextEngineQemuRel)); err != nil {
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

	t.Run("next probe missing", func(t *testing.T) {
		r := newRoot(t)
		fakeSDK(t, r.SDK(), "mas-35", true)
		dir := nextEngine(t, r, true)
		if err := os.Remove(filepath.Join(dir, NextEngineCheck)); err != nil {
			t.Fatal(err)
		}
		if next := r.EngineComponents(NextEngineName); next[1].Installed {
			t.Errorf("emulator installed without its acceleration probe: %+v", next[1])
		}
		if missing := r.MissingFor(NextEngineName); !containsString(missing, EmulatorName) {
			t.Errorf("missing %v, want %q", missing, EmulatorName)
		}
	})
}

// TestNextSystemImageFacts: the API 37 image's real facts - the counted
// unpacked size, which hashes Complete checks and which only install checks.
func TestNextSystemImageFacts(t *testing.T) {
	c := NextSystemImageComponent()
	if c.ExtractedBytes != 2841942515 {
		t.Errorf("ExtractedBytes = %d", c.ExtractedBytes)
	}
	small := map[string]string{
		"kernel-ranchu": "b044f78db74915d62f87d70824538e6061c923883c808af88b905af41cee12be",
		"ramdisk.img":   "0f2e694d5a46e4dd8cd92a62bbfb7f1c4de454348fac21104a6c7e140ed989a7",
	}
	if !reflect.DeepEqual(c.KeyHashes, small) {
		t.Errorf("KeyHashes = %v", c.KeyHashes)
	}
	all := map[string]string{
		"encryptionkey.img": "522bd0b6a2c92e37de465059bb9487bb9597a9aae032b469a8ebe0b38146d8c3",
		"system.img":        "11efb3b1510ec16445a41366d539541ac830c14ba3e7f7d44926370e3c02ec62",
		"vendor.img":        "c48efbd2497b0915563f651da0dbe71df8932eea4810f84a207d2678c0c173a8",
		"kernel-ranchu":     "b044f78db74915d62f87d70824538e6061c923883c808af88b905af41cee12be",
		"ramdisk.img":       "0f2e694d5a46e4dd8cd92a62bbfb7f1c4de454348fac21104a6c7e140ed989a7",
		"source.properties": "f22134fe8689fec1ffa4559e13913a98fe664fcf2a091267be9f20a7b9a78068",
	}
	if !reflect.DeepEqual(c.UnpackedHashes, all) {
		t.Errorf("UnpackedHashes = %v", c.UnpackedHashes)
	}
	for _, big := range []string{"system.img", "vendor.img", "encryptionkey.img"} {
		if _, ok := c.KeyHashes[big]; ok {
			t.Errorf("%s is hashed by Complete", big)
		}
		if c.UnpackedHashes[big] != all[big] {
			t.Errorf("%s is not pinned after unpacking", big)
		}
	}
	// Complete requires exactly one Pkg.Revision line equal to Version once
	// hashes are pinned: the r08 image says 7, so the table says 7.
	if c.Version != "7" || c.Properties != "Pkg.Revision=7\n" || c.StrictRevision {
		t.Errorf("version %q, properties %q, strict %v", c.Version, c.Properties, c.StrictRevision)
	}
}

// TestNextSystemImageCompleteCheapPins: Complete hashes only the small files
// and checks the revision; UnpackedHashes is a separate, install-only check.
func TestNextSystemImageCompleteCheapPins(t *testing.T) {
	c := NextSystemImageComponent()
	c.KeyHashes = map[string]string{"kernel-ranchu": hash("kernel"), "ramdisk.img": hash("ramdisk")}
	c.UnpackedHashes = map[string]string{
		"system.img":        hash("the pinned image"),
		"vendor.img":        hash("vendor"),
		"kernel-ranchu":     hash("kernel"),
		"ramdisk.img":       hash("ramdisk"),
		"source.properties": hash("Pkg.Revision=7\n"),
	}
	dir := testutil.TempDir(t)
	write := func(name, body string) { writeFile(t, filepath.Join(dir, name), []byte(body)) }
	write("kernel-ranchu", "kernel")
	write("ramdisk.img", "ramdisk")
	write("vendor.img", "vendor")
	write("system.img", "another image")
	write("source.properties", "Pkg.Revision=7\n")
	if !c.Complete(dir) {
		t.Fatal("a Pkg.Revision=7 image with matching small files is not complete")
	}
	if bad := c.UnpackedHashMismatch(dir, ""); bad != "system.img" {
		t.Fatalf("unpacked mismatch = %q, want system.img", bad)
	}
	write("system.img", "the pinned image")
	if bad := c.UnpackedHashMismatch(dir, ""); bad != "" {
		t.Fatalf("unpacked mismatch = %q", bad)
	}
	for _, props := range []string{"Pkg.Revision=8\n", "Pkg.Revision=7\nPkg.Revision=7\n", "Pkg.Revision=7\nPkg.Revision=8\n"} {
		write("source.properties", props)
		if c.Complete(dir) {
			t.Errorf("%q: complete", props)
		}
	}
	// fetch wrote source.properties itself: its pin is skipped, nothing else is.
	write("source.properties", "Pkg.Revision=7\n")
	if bad := c.UnpackedHashMismatch(dir, "source.properties"); bad != "" {
		t.Errorf("a written source.properties was checked: %q", bad)
	}
	write("vendor.img", "another vendor")
	if bad := c.UnpackedHashMismatch(dir, "source.properties"); bad != "vendor.img" {
		t.Errorf("unpacked mismatch = %q, want vendor.img", bad)
	}
}

// TestNextMissingErrorAdvice: a missing image sends the user to the download,
// a missing engine to a fresh package, both when both are gone; classic is
// unchanged.
func TestNextMissingErrorAdvice(t *testing.T) {
	r := newRoot(t)
	check := func(name string, missing []string, want ...string) {
		t.Helper()
		e := r.MissingErrorFor(NextEngineName, missing)
		if e == nil || e.Code != errs.NotReady {
			t.Fatalf("%s: %+v", name, e)
		}
		for _, s := range want {
			if !strings.Contains(e.Advice, s) {
				t.Errorf("%s: advice %q lacks %q", name, e.Advice, s)
			}
		}
	}
	check("image", []string{NextSystemImageName}, "components fetch --engine next")
	check("engine", []string{EmulatorName}, "发布包")
	check("both", []string{EmulatorName, NextSystemImageName}, "发布包", "components fetch --engine next")
	if e := r.MissingErrorFor(NextEngineName, []string{EmulatorName}); strings.Contains(e.Advice, "components fetch") {
		t.Errorf("engine advice also sends the user to fetch: %q", e.Advice)
	}
	if e := r.MissingErrorFor(NextEngineName, []string{NextSystemImageName}); strings.Contains(e.Advice, "发布包") {
		t.Errorf("image advice also asks for a package: %q", e.Advice)
	}
	want := r.MissingError([]string{EmulatorName})
	if got := r.MissingErrorFor(ClassicEngineName, []string{EmulatorName}); got.Error() != want.Error() || got.Code != want.Code {
		t.Errorf("classic MissingErrorFor = %v, want %v", got, want)
	}
	// The page decides between the download and the package update by these IDs.
	for _, c := range []struct {
		name    string
		missing []string
		want    string
	}{
		{"image", []string{NextSystemImageName}, "system-image"},
		{"engine", []string{EmulatorName}, "emulator"},
		{"both", []string{EmulatorName, NextSystemImageName}, "emulator,system-image"},
	} {
		if got := errs.DetailsOf(r.MissingErrorFor(NextEngineName, c.missing))[errs.MissingComponents]; got != c.want {
			t.Errorf("%s: %s = %q, want %q", c.name, errs.MissingComponents, got, c.want)
		}
	}
	if d := errs.DetailsOf(r.MissingErrorFor(ClassicEngineName, []string{EmulatorName})); len(d) != 0 {
		t.Errorf("classic error gained details: %v", d)
	}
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

	writeEngineMarker(t, dir, "0.50.1", map[string]string{
		NextEngineLauncher: strings.Repeat("0", 64),
		NextEngineQemuRel:  sum256([]byte("new engine qemu")),
	})
	if ok, why := r.EmulatorSelfBuiltFor(NextEngineName); ok || !strings.Contains(why, "不一致") {
		t.Fatalf("mismatched hash: %v %q", ok, why)
	}

	writeEngineMarker(t, dir, "0.50.1", map[string]string{
		NextEngineLauncher: sum256([]byte("new engine launcher")),
		NextEngineQemuRel:  sum256([]byte("new engine qemu")),
	})
	if ok, why := r.EmulatorSelfBuiltFor(NextEngineName); !ok || why != "" {
		t.Fatalf("matching marker: %v %q", ok, why)
	}
	if b, ok := r.EmulatorBuildFor(NextEngineName); !ok || b.VersionText() != "0.50.1" {
		t.Errorf("marker build = %v %v", b, ok)
	}

	// A marker that does not name the launcher is not a marker for this engine.
	writeEngineMarker(t, dir, "0.50.1", map[string]string{NextEngineQemuRel: sum256([]byte("new engine qemu"))})
	if _, state := ReadEngineMarker(dir); state != EngineMarkerInvalid {
		t.Fatalf("marker without the launcher: %s", state)
	}
	// Nor is one that leaves out qemu: both programs are required.
	writeEngineMarker(t, dir, "0.50.1", map[string]string{NextEngineLauncher: sum256([]byte("new engine launcher"))})
	if _, state := ReadEngineMarker(dir); state != EngineMarkerInvalid {
		t.Fatalf("marker without qemu: %s", state)
	}
}

// TestNextMarkerProblemInCreateError: a marker that is missing, broken or
// mismatched is named as such, not reported as a missing emulator; the files
// being there makes the emulator component installed.
func TestNextMarkerProblemInCreateError(t *testing.T) {
	r := newRoot(t)
	dir := nextEngine(t, r, false)
	if next := r.EngineComponents(NextEngineName); !next[1].Installed {
		t.Errorf("emulator not installed although its files are there: %+v", next[1])
	}
	if ok, why := r.EmulatorSelfBuiltFor(NextEngineName); ok ||
		why != "新引擎目录里没有自编标记，这不是 ModAVD 自己编的新引擎，或者包不完整" {
		t.Fatalf("no marker: %v %q", ok, why)
	}
	if e := r.MissingErrorFor(NextEngineName, []string{EmulatorName}); !strings.Contains(e.Message, "没有自编标记") ||
		strings.Contains(e.Message, "缺少：") || !strings.Contains(e.Advice, "发布包") {
		t.Errorf("no marker error = %v / %q", e, e.Advice)
	}

	writeFile(t, filepath.Join(dir, EngineMarkerFile), []byte("{not json"))
	if ok, why := r.EmulatorSelfBuiltFor(NextEngineName); ok || !strings.Contains(why, "内容不对") {
		t.Fatalf("broken marker: %v %q", ok, why)
	}
	if e := r.MissingErrorFor(NextEngineName, []string{EmulatorName}); !strings.Contains(e.Message, "内容不对") {
		t.Errorf("broken marker error = %v", e)
	}

	writeEngineMarker(t, dir, "0.50.1", map[string]string{
		NextEngineLauncher: strings.Repeat("0", 64),
		NextEngineQemuRel:  sum256([]byte("new engine qemu")),
	})
	if ok, why := r.EmulatorSelfBuiltFor(NextEngineName); ok || !strings.Contains(why, "不一致") {
		t.Fatalf("mismatched marker: %v %q", ok, why)
	}
	if e := r.MissingErrorFor(NextEngineName, []string{EmulatorName}); !strings.Contains(e.Message, "不一致") {
		t.Errorf("mismatched marker error = %v", e)
	}

	// A missing image is still named next to the marker problem.
	if e := r.MissingErrorFor(NextEngineName, []string{EmulatorName, NextSystemImageName}); !strings.Contains(e.Message, NextSystemImageName) {
		t.Errorf("marker + image error = %v", e)
	}
}

// TestNextEngineRealLayout: the component check finds the launcher at the top
// and qemu under bin\, as the real package lays them out.
func TestNextEngineRealLayout(t *testing.T) {
	r := newRoot(t)
	nextEngine(t, r, true)
	if !r.EmulatorPresentFor(NextEngineName) {
		t.Fatal("the real layout is not present")
	}
	if ok, why := r.EmulatorSelfBuiltFor(NextEngineName); !ok {
		t.Fatalf("the real layout is not self-built: %q", why)
	}
}

// TestNextEngineWrongLayout: qemu beside the launcher (the old assumption),
// with nothing under bin\, is not the new engine's layout.
func TestNextEngineWrongLayout(t *testing.T) {
	r := newRoot(t)
	dir := r.EngineEmulatorDir()
	writeFile(t, filepath.Join(dir, NextEngineLauncher), []byte("new engine launcher"))
	writeFile(t, filepath.Join(dir, NextEngineQemu), []byte("new engine qemu"))
	writeFile(t, filepath.Join(dir, EngineProps), []byte("Pkg.Revision=37.9.9\n"))
	if r.EmulatorPresentFor(NextEngineName) {
		t.Fatal("qemu beside the launcher counted as present")
	}
	if missing := r.MissingFor(NextEngineName); !containsString(missing, EmulatorName) {
		t.Fatalf("missing %v, want %q", missing, EmulatorName)
	}
}

// TestNextEngineMarkerPaths: marker keys are relative paths inside the engine
// directory; both programs are required; a recorded file that is gone or does
// not match is a mismatch.
func TestNextEngineMarkerPaths(t *testing.T) {
	base := func(t *testing.T) (string, map[string]string) {
		t.Helper()
		r := newRoot(t)
		dir := nextEngine(t, r, false)
		return dir, map[string]string{
			NextEngineLauncher: sum256([]byte("new engine launcher")),
			NextEngineQemuRel:  sum256([]byte("new engine qemu")),
		}
	}
	t.Run("relative path", func(t *testing.T) {
		dir, hashes := base(t)
		writeFile(t, filepath.Join(dir, "lib", "extra.dll"), []byte("extra"))
		hashes["lib/extra.dll"] = sum256([]byte("extra"))
		writeEngineMarker(t, dir, "0.50.1", hashes)
		if _, state := ReadEngineMarker(dir); state != EngineMarkerOK {
			t.Fatalf("a relative path key: %s", state)
		}
	})
	for _, key := range []string{"../x", "/x", `a\b`, "C:x", "a//b", "a/"} {
		t.Run("bad key "+key, func(t *testing.T) {
			dir, hashes := base(t)
			hashes[key] = strings.Repeat("0", 64)
			writeEngineMarker(t, dir, "0.50.1", hashes)
			if _, state := ReadEngineMarker(dir); state != EngineMarkerInvalid {
				t.Fatalf("key %q: %s", key, state)
			}
		})
	}
	t.Run("old format", func(t *testing.T) {
		dir, hashes := base(t)
		delete(hashes, NextEngineQemuRel)
		writeEngineMarker(t, dir, "0.50.1", hashes)
		if _, state := ReadEngineMarker(dir); state != EngineMarkerInvalid {
			t.Fatalf("a launcher-only marker: %s", state)
		}
	})
	t.Run("qemu mismatch", func(t *testing.T) {
		dir, hashes := base(t)
		hashes[NextEngineQemuRel] = strings.Repeat("0", 64)
		writeEngineMarker(t, dir, "0.50.1", hashes)
		if _, state := ReadEngineMarker(dir); state != EngineMarkerMismatch {
			t.Fatalf("qemu hash mismatch: %s", state)
		}
	})
	t.Run("recorded file missing", func(t *testing.T) {
		dir, hashes := base(t)
		hashes["bin/gone.dll"] = strings.Repeat("0", 64)
		writeEngineMarker(t, dir, "0.50.1", hashes)
		if _, state := ReadEngineMarker(dir); state != EngineMarkerMismatch {
			t.Fatalf("a recorded file that is gone: %s", state)
		}
	})
}
