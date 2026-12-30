package framegen

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"modavd/internal/jsonord"
	"modavd/internal/testutil"
)

func meta(t *testing.T, text string) *jsonord.Obj {
	t.Helper()
	v, err := jsonord.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return v.Obj()
}

func TestFromMeta(t *testing.T) {
	off := Settings{Backend: Off, Multiplier: 2, Upscale: Off}
	if got := FromMeta(nil); got != off {
		t.Fatalf("no metadata: %+v", got)
	}
	for text, want := range map[string]Settings{
		`{}`: off,
		`{"frameGeneration":true,"superResolution":"4k"}`:                                    off,
		`{"frameGeneration":"dlss","frameGenerationMultiplier":4,"superResolution":"1440p"}`: {DLSS, 4, "1440p"},
		`{"frameGeneration":"fsr","frameGenerationMultiplier":4}`:                            {FSR, 2, Off},
		`{"frameGeneration":"xess","frameGenerationMultiplier":6}`:                           {XeSS, 4, Off},
		`{"frameGeneration":"dlss","frameGenerationMultiplier":1}`:                           {DLSS, 2, Off},
	} {
		if got := FromMeta(meta(t, text)); got != want {
			t.Errorf("%s: %+v, want %+v", text, got, want)
		}
	}
}

func TestChange(t *testing.T) {
	str, num := func(s string) *string { return &s }, func(n int) *int { return &n }
	if (Change{}).Any() || !(Change{Multiplier: num(2)}).Any() {
		t.Fatal("Any")
	}
	for _, bad := range []Change{{Backend: str("auto")}, {Multiplier: num(1)}, {Multiplier: num(7)}, {Upscale: str("4k")}} {
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	good := Change{Backend: str(DLSS), Multiplier: num(3), Upscale: str("2160p")}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	o := meta(t, `{"title":"x"}`)
	good.Write(o)
	if got := FromMeta(o); got != (Settings{DLSS, 3, "2160p"}) {
		t.Fatalf("written: %+v", got)
	}
	Change{Backend: str(Off)}.Write(o)
	if got := FromMeta(o); got != (Settings{Off, 2, "2160p"}) {
		t.Fatalf("one of them: %+v", got)
	}
}

func TestEnvironment(t *testing.T) {
	base := []string{"PATH=x", "modavd_host_frame_generation=1", "MODAVD_HOST_FRAME_GENERATION_DLSS=1", "MODAVD_HOST_SUPER_RESOLUTION=2160p"}
	for _, c := range []struct {
		s    Settings
		want []string
	}{
		{Settings{Off, 2, Off}, []string{"PATH=x"}},
		{Settings{FSR, 2, Off}, []string{"PATH=x", "MODAVD_HOST_FRAME_GENERATION=1", "MODAVD_HOST_FRAME_GENERATION_FSR=1", "MODAVD_HOST_FRAME_GENERATION_MULTIPLIER=2"}},
		{Settings{Off, 2, "1440p"}, []string{"PATH=x", "MODAVD_HOST_SUPER_RESOLUTION=1440p", "MODAVD_HOST_SUPER_RESOLUTION_BACKEND=fsr1"}},
		{Settings{XeSS, 3, "1080p"}, []string{"PATH=x", "MODAVD_HOST_FRAME_GENERATION=1", "MODAVD_HOST_FRAME_GENERATION_XESS=1", "MODAVD_HOST_FRAME_GENERATION_MULTIPLIER=3",
			"MODAVD_HOST_SUPER_RESOLUTION=1080p", "MODAVD_HOST_SUPER_RESOLUTION_BACKEND=fsr1"}},
		{Settings{DLSS, 2, "1440p"}, []string{"PATH=x", "MODAVD_HOST_FRAME_GENERATION=1", "MODAVD_HOST_FRAME_GENERATION_DLSS=1", "MODAVD_HOST_FRAME_GENERATION_MULTIPLIER=2",
			"MODAVD_HOST_SUPER_RESOLUTION=1440p", "MODAVD_HOST_SUPER_RESOLUTION_BACKEND=dlss"}},
	} {
		if got := Environment(base, c.s); !slices.Equal(got, c.want) {
			t.Errorf("%+v:\n got %v\nwant %v", c.s, got, c.want)
		}
	}
}

func testRuntime(t *testing.T) (sdk, window string) {
	t.Helper()
	old := runtimes
	t.Cleanup(func() { runtimes = old })
	runtimes = []Runtime{{ID: DLSS, Name: "test", Version: "2", Sub: "dlss", Files: []File{{Name: "a.dll", Size: 3}, {Name: "b.dll", Size: 4}}}}
	dir := testutil.TempDir(t)
	return filepath.Join(dir, "sdk"), filepath.Join(dir, "window")
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPlace(t *testing.T) {
	sdk, window := testRuntime(t)
	r, _ := RuntimeOf(DLSS)
	from := r.Path(sdk)
	write(t, filepath.Join(from, "a.dll"), "aaa")
	if err := Place(sdk, window, DLSS); err != ErrMissing {
		t.Fatalf("incomplete runtime: %v", err)
	}
	write(t, filepath.Join(from, "b.dll"), "bbbb")
	dlss := meta(t, `{"frameGeneration":"dlss"}`)
	if r.Ready(from) || WantsDepth(dlss, sdk) {
		t.Fatal("ready without its version")
	}
	if err := r.WriteVersion(from); err != nil {
		t.Fatal(err)
	}
	if !WantsDepth(dlss, sdk) || WantsDepth(meta(t, `{"frameGeneration":"fsr"}`), sdk) || WantsDepth(nil, sdk) {
		t.Fatal("depth is for DLSS that is here")
	}
	old := filepath.Join(window, "dlss", "a.dll")
	write(t, old, "old") // of another version, the same size
	stamp := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Place(sdk, window, DLSS); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"a.dll": "aaa", "b.dll": "bbbb"} {
		if b, err := os.ReadFile(filepath.Join(window, "dlss", name)); err != nil || string(b) != want {
			t.Errorf("%s = %q, %v", name, b, err)
		}
	}
	// removed under both names; what is not there is no error
	for range 2 {
		if err := Remove(sdk, window, DLSS); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{from, filepath.Join(window, "dlss", "a.dll"), filepath.Join(window, "dlss", "b.dll")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s is still there: %v", path, err)
		}
	}
	write(t, filepath.Join(from, "a.dll"), "aaa")
	write(t, filepath.Join(from, "b.dll"), "bbbb")
	if err := r.WriteVersion(from); err != nil {
		t.Fatal(err)
	}
	if err := Place(sdk, window, DLSS); err != nil {
		t.Fatal(err)
	}
	// the window program's folder goes with an update; the runtime does not
	if err := os.RemoveAll(window); err != nil {
		t.Fatal(err)
	}
	if !r.Ready(from) {
		t.Fatal("the kept files went with the window program's folder")
	}
	if err := Place(sdk, window, "nope"); err == nil {
		t.Fatal("unknown runtime")
	}
}

func TestCopyWhenLinksAreNotPossible(t *testing.T) {
	dir := testutil.TempDir(t)
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	write(t, from, "text")
	info, err := os.Stat(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyFile(from, to, info); err != nil {
		t.Fatal(err)
	}
	got, err := os.Stat(to)
	if err != nil || !got.ModTime().Equal(info.ModTime()) || got.Size() != info.Size() {
		t.Fatalf("copy: %v, %v", got, err)
	}
}

func TestPins(t *testing.T) {
	for _, r := range Runtimes() {
		if len(r.Licenses) == 0 {
			t.Errorf("%s has no terms", r.ID)
		}
		for _, f := range append(r.Licenses[:len(r.Licenses):len(r.Licenses)], r.Files...) {
			if len(f.SHA256) != 64 || f.Size <= 0 || f.URL == "" || f.Packed > 0 && f.Offset+f.Packed > f.Total {
				t.Errorf("%s: %+v", r.ID, f)
			}
		}
	}
}
