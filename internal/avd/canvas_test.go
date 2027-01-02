//go:build windows

package avd

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

func nextInstance(t *testing.T, config, hardware, resolution string) *root.Root {
	t.Helper()
	r := newRoot(t)
	writeFile(t, ConfigPath(r, 0), []byte(config))
	writeFile(t, IniPath(r, 0), []byte("path="+Dir(r, 0)+"\n"))
	if hardware != "" {
		writeFile(t, filepath.Join(Dir(r, 0), "hardware-qemu.ini"), []byte(hardware))
	}
	if resolution != "" {
		if err := instsettings.Save(Dir(r, 0), engine.Next, [][2]string{{instsettings.KeyResolution, resolution}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.UpdateInstanceMeta(0, map[string]*jsonord.Value{"engine": jsonord.NewString("next"), "initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	return r
}

func display(w, h, orientation string) string {
	return "hw.lcd.width=" + w + "\nhw.lcd.height=" + h + "\nhw.initialOrientation=" + orientation + "\n"
}

// Old data, a click on the rotation button and an edit of modavd.toml, each up to a second boot.
func TestBootCanvasHasTheShapeOfTheDirection(t *testing.T) {
	for _, tc := range []struct {
		name, config, hardware, toml string
		want                         DisplaySize
		orientation, wantToml        string
		reset                        bool
	}{
		{"old portrait", display("1280", "720", "portrait"), display("1280", "720", "portrait"), "", DisplaySize{720, 1280}, "portrait", "auto", true},
		{"old portrait 1080", display("1920", "1080", "portrait"), display("1920", "1080", "portrait"), "", DisplaySize{1080, 1920}, "portrait", "auto", true},
		{"old portrait custom", display("1600", "900", "portrait"), display("1600", "900", "portrait"), "1600x900", DisplaySize{900, 1600}, "portrait", "900x1600", true},
		{"landscape stays", display("1280", "720", "landscape"), display("1280", "720", "landscape"), "", DisplaySize{1280, 720}, "landscape", "auto", false},
		{"portrait stays", display("720", "1280", "portrait"), display("720", "1280", "portrait"), "", DisplaySize{720, 1280}, "portrait", "auto", false},
		{"turned back by the button", display("720", "1280", "landscape"), display("720", "1280", "portrait"), "", DisplaySize{1280, 720}, "landscape", "auto", true},
		{"button with a custom size", display("900", "1600", "landscape"), display("900", "1600", "portrait"), "900x1600", DisplaySize{1600, 900}, "landscape", "1600x900", true},
		{"file edited to tall", display("1280", "720", "landscape"), display("1280", "720", "landscape"), "900x1600", DisplaySize{900, 1600}, "portrait", "900x1600", true},
		{"file edited to wide", display("900", "1600", "portrait"), display("900", "1600", "portrait"), "1600x900", DisplaySize{1600, 900}, "landscape", "1600x900", true},
		{"imported portrait", display("720", "1280", "portrait"), "", "", DisplaySize{720, 1280}, "portrait", "auto", true},
		{"imported landscape", display("1280", "720", "landscape"), "", "", DisplaySize{1280, 720}, "landscape", "auto", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := nextInstance(t, tc.config, tc.hardware, tc.toml)
			check := func(when string) {
				t.Helper()
				in, err := Get(r, 0)
				if err != nil {
					t.Fatal(err)
				}
				if w, h, _ := in.Display(0); (DisplaySize{w, h}) != tc.want || in.Orientation() != tc.orientation {
					t.Fatalf("%s: %dx%d %s, want %v %s", when, w, h, in.Orientation(), tc.want, tc.orientation)
				}
			}
			check("before the boot")
			for boot, wantWrite := range []bool{true, false} {
				wrote, err := ApplyDisplay(r, 0)
				if err != nil || (boot == 1 && wrote != wantWrite) {
					t.Fatalf("boot %d: %v, %v", boot, wrote, err)
				}
				check("after a boot")
			}
			cfg, err := ReadIni(ConfigPath(r, 0))
			if err != nil || cfg.Value("hw.lcd.width") != strconv.Itoa(tc.want.Width) || cfg.Value("hw.lcd.height") != strconv.Itoa(tc.want.Height) || cfg.Value("hw.initialOrientation") != tc.orientation {
				t.Fatalf("config.ini: %v %v", cfg, err)
			}
			if s, _ := instsettings.Load(Dir(r, 0), nil); s.Resolution != tc.wantToml {
				t.Fatalf("modavd.toml: %q, want %q", s.Resolution, tc.wantToml)
			}
			if got := RotationResetPending(r, 0); got != tc.reset {
				t.Fatalf("rotation reset pending = %t", got)
			}
			if tc.reset {
				if err := RotationResetDone(r, 0); err != nil || RotationResetPending(r, 0) {
					t.Fatalf("reset not done: %v", err)
				}
			}
		})
	}
}

// What a client can send, on an old portrait instance with a custom size that has not been booted since.
func TestUpdateSizeDecidesDirection(t *testing.T) {
	portrait, landscape, preset, dpi := OrientationPortrait, OrientationLandscape, 1080, 320
	for _, tc := range []struct {
		name string
		opt  UpdateOptions
		want DisplaySize
		toml string
	}{
		{"tall size", UpdateOptions{Size: &DisplaySize{720, 1280}}, DisplaySize{720, 1280}, "auto"},
		{"wide size", UpdateOptions{Size: &DisplaySize{1280, 720}}, DisplaySize{1280, 720}, "auto"},
		{"tall custom", UpdateOptions{Size: &DisplaySize{1080, 2400}}, DisplaySize{1080, 2400}, "1080x2400"},
		{"old client: wide size and portrait", UpdateOptions{Size: &DisplaySize{2400, 1080}, Orientation: &portrait}, DisplaySize{1080, 2400}, "1080x2400"},
		{"only the orientation", UpdateOptions{Orientation: &landscape}, DisplaySize{1600, 900}, "1600x900"},
		{"a preset keeps the direction", UpdateOptions{Resolution: &preset}, DisplaySize{1080, 1920}, "auto"},
		{"another setting", UpdateOptions{DPI: &dpi}, DisplaySize{900, 1600}, "900x1600"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := nextInstance(t, "hw.ramSize=6144\nhw.cpu.ncore=6\ndisk.dataPartition.size=64G\n"+display("1600", "900", "portrait"), display("1600", "900", "portrait"), "1600x900")
			if _, err := Update(r, 0, tc.opt); err != nil {
				t.Fatal(err)
			}
			for _, when := range []string{"saved", "booted"} {
				in, err := Get(r, 0)
				if err != nil {
					t.Fatal(err)
				}
				if w, h, _ := in.Display(0); (DisplaySize{w, h}) != tc.want || in.Orientation() != tc.want.orientation() {
					t.Fatalf("%s: %dx%d %s, want %v", when, w, h, in.Orientation(), tc.want)
				}
				if s, _ := instsettings.Load(Dir(r, 0), nil); s.Resolution != tc.toml {
					t.Fatalf("%s: modavd.toml %q, want %q", when, s.Resolution, tc.toml)
				}
				if _, err := ApplyDisplay(r, 0); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// The classic engine is frozen: a tall size is the wide canvas and the orientation there.
func TestClassicKeepsTheWideCanvas(t *testing.T) {
	r := newRoot(t)
	size := DisplaySize{900, 1600}
	in, err := Create(r, 0, CreateOptions{MemoryMB: 4096, CPU: 4, FPS: 60, DataPartitionGB: 64, Size: &size})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if w, h, _ := in.Display(0); w != 1600 || h != 900 || in.Orientation() != OrientationPortrait {
			t.Fatalf("%dx%d %s", w, h, in.Orientation())
		}
		if _, err := ApplyDisplay(r, 0); err != nil {
			t.Fatal(err)
		}
		if in, err = Get(r, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(ConfigPath(r, 0)); err != nil {
		t.Fatal(err)
	}
}
