package boot

import (
	"errors"
	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/logx"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"modavd/internal/emu/guesthome"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestPyList(t *testing.T) {
	if got := contract.PyList([]string{"基础设置: x", "禁用预装应用: y"}); got != "['基础设置: x', '禁用预装应用: y']" {
		t.Errorf("pyList = %q", got)
	}
	if got := contract.PyList(nil); got != "[]" {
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
		if got := contract.PyRepr(in); got != want {
			t.Errorf("contract.PyRepr(%q) = %s, want %s", in, got, want)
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
	testutil.WriteLauncherFixture(t, r.Dir, []byte("apk"))
	before := `{"adbServerPort": 20089, "instances": {"1": {"memoryMb": 4096}, "2": {"memoryMb": 6144, "initialized": false, "createdAt": "2026-10-28T10:00:00"}}}`
	if err := os.WriteFile(r.MetadataPath(), []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	if Initialized(r, 2) {
		t.Fatal("initialized before the first boot")
	}
	renderer := "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0"
	// The classic first boot records no render setting ("" keeps the record as it was).
	if err := RecordInitialization(r, 2, true, guesthome.Package, renderer, false, "", nil); err != nil {
		t.Fatal(err)
	}
	if !Initialized(r, 2) {
		t.Error("not initialized after writeInitMeta")
	}
	meta := r.InstanceMeta(2)
	wantKeys := []string{"memoryMb", "initialized", "createdAt", "initializedAt", "launcher", "renderer",
		"softwareRenderer", "initErrors", "launcherVersionCode"}
	if got := meta.Keys(); !reflect.DeepEqual(got, wantKeys) {
		t.Errorf("keys %q, want %q", got, wantKeys)
	}
	if code, _ := meta.Get("launcherVersionCode").Int(); code != testutil.LauncherFixtureCode {
		t.Errorf("launcherVersionCode = %d", code)
	}
	if s, _ := meta.Get("launcher").Str(); s != guesthome.Package {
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
	if err := RecordInitialization(r, 2, false, "pixel", "", false, "", []string{"禁用预装应用: x"}); err != nil {
		t.Fatal(err)
	}
	if Initialized(r, 2) {
		t.Error("initialized despite failures")
	}
	if items := r.InstanceMeta(2).Get("initErrors").Items(); len(items) != 1 {
		t.Errorf("initErrors = %v", items)
	}

	// an instance that has no entry yet gets one
	if err := RecordInitialization(r, 3, true, "pixel", "", false, "", nil); err != nil || !Initialized(r, 3) {
		t.Errorf("new entry: %v", err)
	}

	// ModAVD/ModAVD#612: the new engine's first boot records the render setting the detection was made with, right
	// after softwareRenderer.
	if err := RecordInitialization(r, 4, true, "pixel", renderer, true, "software", nil); err != nil {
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
	if err := RecordInitialization(r, 4, true, "pixel", "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.InstanceMeta(4).Get("renderer").Str(); got != renderer {
		t.Errorf("an empty read overwrote the renderer: %q", got)
	}
	if mode, _ := r.InstanceMeta(4).Get("gpuMode").Str(); mode != "software" {
		t.Errorf("an empty read overwrote gpuMode: %q", mode)
	}
	// ... and it adds no empty keys to an instance that had none.
	if err := RecordInitialization(r, 5, true, "pixel", "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"renderer", "softwareRenderer", "gpuMode"} {
		if r.InstanceMeta(5).Get(key) != nil {
			t.Errorf("an empty read recorded %s", key)
		}
	}
}

func TestInitializeNextStopsBeforePublishingAndKeepsPreviousFailures(t *testing.T) {
	const index = 1
	for _, closed := range []bool{true, false} {
		r := &root.Root{Dir: t.TempDir()}
		var order []string
		fail := errors.New("window closed")
		steps := 0
		op := NextInitialization{
			ClassicInitialization: ClassicInitialization{
				Basic:               func() adb.Result { order = append(order, "bluetooth"); return adb.Result{} },
				DisablePreinstalled: func() string { order = append(order, "debloat"); return "some apps remain" },
				Launcher:            func() string { t.Fatal("launcher without APK must not be installed"); return "" },
				Renderer: func(string) (string, bool, bool) {
					order = append(order, "renderer")
					return "device", true, true
				},
			},
			Check: func() error {
				steps++
				if steps == 2 && closed {
					return fail
				}
				return nil
			},
			LauncherAvailable:  func() bool { return false },
			GPUConfig:          func() string { return "software" },
			Orientation:        func() error { order = append(order, "orientation"); return nil },
			Zone:               func() error { order = append(order, "zone"); return nil },
			Language:           func() error { t.Fatal("unrooted initialization must not apply language"); return nil },
			RecordPreinstalled: func() { t.Fatal("failed debloat must not be recorded complete") },
		}
		err := InitializeNext(r, index, logx.Nop(), nil, NextInput{Launched: true}, op)
		if want := []string{"bluetooth", "debloat", "renderer", "orientation", "zone"}; !slices.Equal(order, want) {
			t.Errorf("steps %v; want %v", order, want)
		}
		if closed {
			if !errors.Is(err, fail) || r.InstanceMeta(index).Get("initialized") != nil {
				t.Fatalf("stop recorded a partial init: %v; %v", err, r.InstanceMeta(index))
			}
		} else if err != nil || Initialized(r, index) ||
			len(r.InstanceMeta(index).Get("initErrors").Items()) != 1 {
			t.Fatalf("result lost failure: %v", err)
		}
	}
}
