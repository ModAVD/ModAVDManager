package engine_test

import (
	"path/filepath"
	"slices"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

func metaWith(v *jsonord.Value) *jsonord.Obj {
	o := jsonord.NewObject().Obj()
	o.Set(root.InstanceEngineKey, v)
	return o
}

func TestOf(t *testing.T) {
	for _, c := range []struct {
		name string
		meta *jsonord.Obj
		want engine.Kind
		ok   bool
	}{
		{"nil metadata", nil, engine.Classic, true},
		{"no key", jsonord.NewObject().Obj(), engine.Classic, true},
		{"explicit classic", metaWith(jsonord.NewString("classic")), engine.Classic, true},
		{"empty string", metaWith(jsonord.NewString("")), engine.Classic, true},
		{"unknown engine", metaWith(jsonord.NewString("next")), engine.Kind("next"), false},
		{"non-string", metaWith(jsonord.NewInt(1)), "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := engine.Of(c.meta)
			if got != c.want || ok != c.ok {
				t.Errorf("Of = (%q, %v), want (%q, %v)", got, ok, c.want, c.ok)
			}
		})
	}
}

// TestForClassicMatchesPlatform: the classic spec is the current Platform's
// engine-side values, so moving them out later cannot change them silently.
func TestForClassicMatchesPlatform(t *testing.T) {
	p := root.CurrentPlatform()
	s, ok := engine.For(engine.Classic)
	if !ok {
		t.Fatal("For(Classic) not ok")
	}
	for _, c := range []struct {
		name      string
		got, want string
	}{
		{"launcher", s.Launcher, p.Emulator},
		{"qemu", s.Qemu, p.QEMU},
		{"qemu dir", s.QemuDir, p.QemuDir},
		{"qemu headless", s.QemuHeadless, p.QEMUHeadless},
		{"target API", s.TargetAPI, p.TargetAPI},
		{"image sysdir", s.ImageSysdir, p.SystemImageDir + string(filepath.Separator)},
		{"image name", s.ImageName, p.SystemImageName},
		{"guest ABI", s.GuestABI, p.GuestABI},
		{"guest arch", s.GuestArch, p.GuestArch},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
	if s.Kind != engine.Classic || s.Dir != "" || s.RunLockDir == "" || len(s.DataDisk) == 0 {
		t.Errorf("classic spec incomplete: %+v", s)
	}
	if s.Window != engine.WindowEmulator || s.Screenshot != engine.ScreenshotSharedMemory {
		t.Errorf("classic window/screenshot = %q/%q", s.Window, s.Screenshot)
	}
	if d := s.Disk; !d.Info || !d.Compact || !d.Trim || !d.DownloadDisk || !d.Grow {
		t.Errorf("classic disk ops = %+v", d)
	}
	if f := s.Features; !f.Bridge || !f.PlayStore || !f.KernelSU || !f.GuestLibPatches || f.PreviewOnly {
		t.Errorf("classic features = %+v", f)
	}
}

// TestClassicSpecMatchesAvdOptions: the spec's memory options are the ones avd
// validates against (engine cannot import avd, so the values are repeated).
func TestClassicSpecMatchesAvdOptions(t *testing.T) {
	s, ok := engine.For(engine.Classic)
	if !ok {
		t.Fatal("For(Classic) not ok")
	}
	if !slices.Equal(s.MemoryChoices, avd.MemoryChoicesMB) {
		t.Errorf("memory choices = %v, want %v", s.MemoryChoices, avd.MemoryChoicesMB)
	}
	if s.DefaultMemoryMB != avd.DefaultMemoryMB {
		t.Errorf("default memory = %d, want %d", s.DefaultMemoryMB, avd.DefaultMemoryMB)
	}
}

func TestForOnlyClassic(t *testing.T) {
	if _, ok := engine.For(""); !ok {
		t.Error(`For("") not ok: the zero Kind is classic`)
	}
	for _, k := range []engine.Kind{"next", "bogus"} {
		if _, ok := engine.For(k); ok {
			t.Errorf("For(%q) ok, want false: this version describes only the classic engine", k)
		}
	}
}
