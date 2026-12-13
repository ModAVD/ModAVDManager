//go:build windows

package components

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/root"
)

// setupNext is setup for a run that may use the new engine's catalogue: the
// classic table is specs, the new engine's next.
func setupNext(t *testing.T, specs, next []root.SDKComponent) {
	t.Helper()
	setup(t, specs...)
	old := nextComponentCatalogue
	nextComponentCatalogue = func() []root.SDKComponent { return append([]root.SDKComponent(nil), next...) }
	t.Cleanup(func() { nextComponentCatalogue = old })
}

// TestFetchEngineNextIsOptIn: without --engine next the new image is not even
// looked at (the classic run ends when its own components are complete), and
// with it the new catalogue is fetched.
func TestFetchEngineNextIsOptIn(t *testing.T) {
	pt := ptZip(t, adbBody)
	img := imgZip(t)
	setupNext(t, []root.SDKComponent{ptSpec(pt)}, []root.SDKComponent{imgSpec(img)})
	m := newMirror(t, map[string][]byte{"pt.zip": pt})
	r := tempRoot(t)

	if out := fetch(t, nil, r, opts(m)); out.err != nil {
		t.Fatal(out.err)
	}
	requests := len(m.zipReqs())
	out := fetch(t, nil, r, opts(m))
	if out.err != nil {
		t.Fatalf("second classic fetch: %v", out.err)
	}
	if got := len(m.zipReqs()); got != requests {
		t.Fatalf("a classic fetch touched the new engine's image: %d requests, want %d", got, requests)
	}
	if exists(filepath.Join(r.SDK(), "system-images", "test", "x86_64")) {
		t.Fatal("the new engine's image was installed without --engine next")
	}

	m.files["x86_64-test.zip"] = img
	o := opts(m)
	o.EngineNext = true
	out = fetch(t, nil, r, o)
	if out.err != nil {
		t.Fatalf("--engine next: %v", out.err)
	}
	if !exists(filepath.Join(r.SDK(), "system-images", "test", "x86_64", "system.img")) {
		t.Fatal("--engine next did not install the new engine's image")
	}
	if !out.said("新引擎的 adb、Android 37.0 系统镜像") {
		t.Errorf("the new engine's run was not named: %v", out.infos)
	}
}

// TestFetchNextOnlyRoot: a root whose only engine is the new one (engine-next\
// emulator.exe, no classic launcher) is a ModAVD root too.
func TestFetchNextOnlyRoot(t *testing.T) {
	setupNext(t, nil, nil)
	r := tempRoot(t)
	if err := os.Remove(filepath.Join(r.SDK(), "emulator", root.CurrentPlatform().Emulator)); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(r.SDK(), "emulator", root.NextEngineDir, "emulator.exe"), "MZ")
	if out := fetch(t, nil, r, Options{}); out.err != nil {
		t.Fatalf("next-only root: %v", out.err)
	}
}

// TestNextSystemImageIsRecognisedByHashNotRevision: the r08 archive's
// source.properties says Pkg.Revision=7. The image is recognised by the
// archive's coordinates and hash, so a Pkg.Revision=7 image installs and counts
// as complete - it is never required to say 8.
func TestNextSystemImageIsRecognisedByHashNotRevision(t *testing.T) {
	c := root.NextSystemImageComponent()
	if c.StrictRevision {
		t.Fatal("the API 37 image must not be recognised by Pkg.Revision")
	}
	if c.Version != "7" {
		t.Fatalf("the r08 image's own revision is 7, table says %q", c.Version)
	}
	zip := makeZip(t,
		zentry{"x86_64/system.img", "system image"},
		zentry{"x86_64/vendor.img", "vendor"},
		zentry{"x86_64/kernel-ranchu", "kernel"},
		zentry{"x86_64/ramdisk.img", "ramdisk"},
		zentry{"x86_64/source.properties", "Pkg.Revision=7\n"},
	)
	c.Size, c.SHA1, c.SHA256 = int64(len(zip)), sum1(zip), sum256(string(zip))
	// The real pins are the maintainers' files; use this archive's contents.
	c.KeyHashes = map[string]string{"kernel-ranchu": sum256("kernel"), "ramdisk.img": sum256("ramdisk")}
	c.UnpackedHashes = map[string]string{
		"system.img": sum256("system image"), "vendor.img": sum256("vendor"),
		"kernel-ranchu": sum256("kernel"), "ramdisk.img": sum256("ramdisk"),
		"source.properties": sum256("Pkg.Revision=7\n"),
	}
	setupNext(t, nil, []root.SDKComponent{c})
	m := newMirror(t, map[string][]byte{"x86_64-37.0_r08.zip": zip})
	r := tempRoot(t)
	o := opts(m)
	o.EngineNext = true
	out := fetch(t, nil, r, o)
	if out.err != nil {
		t.Fatalf("a Pkg.Revision=7 image was refused: %v", out.err)
	}
	dir := c.Dir(r.SDK())
	if !c.Complete(dir) || root.Revision(dir) != "7" {
		t.Fatalf("installed image: complete %v, revision %q", c.Complete(dir), root.Revision(dir))
	}
	if out.warned("和本包测试过的") {
		t.Errorf("the image's own revision was treated as the download's: %v", out.warns)
	}
}

// TestFetchNextSystemImageVerifiesUnpacked: the files Complete must not hash
// are checked once after unpacking - a substituted system.img is refused and
// nothing is installed.
func TestFetchNextSystemImageVerifiesUnpacked(t *testing.T) {
	c := root.NextSystemImageComponent()
	c.KeyHashes = map[string]string{"kernel-ranchu": sum256("kernel"), "ramdisk.img": sum256("ramdisk")}
	c.UnpackedHashes = map[string]string{"system.img": sum256("the pinned image")}
	zip := makeZip(t,
		zentry{"x86_64/system.img", "another image"},
		zentry{"x86_64/vendor.img", "vendor"},
		zentry{"x86_64/kernel-ranchu", "kernel"},
		zentry{"x86_64/ramdisk.img", "ramdisk"},
		zentry{"x86_64/source.properties", "Pkg.Revision=7\n"},
	)
	c.Size, c.SHA1, c.SHA256 = int64(len(zip)), sum1(zip), sum256(string(zip))
	setupNext(t, nil, []root.SDKComponent{c})
	m := newMirror(t, map[string][]byte{"x86_64-37.0_r08.zip": zip})
	r := tempRoot(t)
	o := opts(m)
	o.EngineNext = true
	out := fetch(t, nil, r, o)
	if out.err == nil {
		t.Fatal("a substituted system.img was installed")
	}
	if !strings.Contains(out.err.Error(), "system.img") {
		t.Errorf("error does not name the file: %v", out.err)
	}
	if exists(c.Dir(r.SDK())) {
		t.Fatal("the image was moved into place anyway")
	}
}
