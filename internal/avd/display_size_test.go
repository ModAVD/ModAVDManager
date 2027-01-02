package avd

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

func TestDisplayRequest(t *testing.T) {
	preset, zero, w, h := 1080, 0, 1600, 900
	if size, err := DisplayRequest(&preset, nil, nil); err != nil || size != nil {
		t.Fatalf("preset: %v, %v", size, err)
	}
	for _, args := range [][3]*int{{nil, &w, nil}, {nil, nil, &h}, {&preset, &w, &h}, {&zero, &w, &h}} {
		if _, err := DisplayRequest(args[0], args[1], args[2]); err == nil {
			t.Errorf("accepted incomplete or mixed dimensions %v", args)
		}
	}
	if _, err := ValidateDisplay(&zero, nil); err == nil {
		t.Error("accepted response-only preset 0")
	}
	for _, bad := range []DisplaySize{{0, 0}, {160, 158}, {1601, 900}, {1600, 901}, {4098, 2160}, {2160, 4098}} {
		if _, err := DisplayRequest(nil, &bad.Width, &bad.Height); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	for _, good := range []DisplaySize{{160, 160}, {1366, 768}, {4096, 4096}, {900, 1600}} {
		if size, err := DisplayRequest(nil, &good.Width, &good.Height); err != nil || size == nil || *size != good {
			t.Errorf("%v: %v, %v", good, size, err)
		}
	}
}

func TestCustomDisplaySurvivesBoot(t *testing.T) {
	for _, tc := range []struct {
		size        DisplaySize
		preset, dpi int
	}{
		{DisplaySize{1600, 900}, 0, 280},
		{DisplaySize{1024, 600}, 0, 240},
		{DisplaySize{900, 1600}, 0, 280},
		{DisplaySize{720, 720}, 0, 240},
		{DisplaySize{1280, 720}, 720, 240},
		{DisplaySize{1920, 1080}, 1080, 280},
	} {
		t.Run(tc.size.String(), func(t *testing.T) {
			r, err := root.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := ConfigPath(r, 0)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			data := fmt.Sprintf("hw.lcd.width=%d\nhw.lcd.height=%d\nhw.lcd.density=400\n", tc.size.Width, tc.size.Height)
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			for _, wantWrite := range []bool{true, false} {
				if wrote, err := ApplyDisplay(r, 0); err != nil || wrote != wantWrite {
					t.Fatalf("ApplyDisplay = %v, %v", wrote, err)
				}
			}
			cfg, err := ReadIni(path)
			if err != nil {
				t.Fatal(err)
			}
			in := &Instance{Config: cfg}
			w, h, dpi := in.Display(0)
			if (DisplaySize{w, h}) != tc.size || dpi != tc.dpi || in.Resolution() != tc.preset || cfg.Value("hw.lcd.density") != strconv.Itoa(tc.dpi) {
				t.Fatalf("got %dx%d, dpi %d, preset %d", w, h, dpi, in.Resolution())
			}
		})
	}
}

// An import registers a copied folder: the size goes into the file it did not bring along.
func TestSaveNewSize(t *testing.T) {
	custom, preset := DisplaySize{1600, 900}, DisplaySize{1280, 720}
	for _, tc := range []struct {
		opt  CreateOptions
		want string
	}{
		{CreateOptions{Engine: engine.Next, Size: &custom}, "1600x900"},
		{CreateOptions{Engine: engine.Next, Size: &preset}, instsettings.AutoValue},
		{CreateOptions{Engine: engine.Next, Resolution: 720}, instsettings.AutoValue},
	} {
		dir := t.TempDir()
		if err := SaveNewSize(dir, tc.opt); err != nil {
			t.Fatal(err)
		}
		if s, _ := instsettings.Load(dir, nil); s.Resolution != tc.want {
			t.Errorf("%+v: %q, want %q", tc.opt.Size, s.Resolution, tc.want)
		}
	}
}
