package guesttune

import (
	"modavd/internal/avd"
	"os"
	"path/filepath"
	"testing"
)

func TestBootRotationUsesRunningCanvas(t *testing.T) {
	cfg := avd.NewIni()
	cfg.Set("hw.lcd.width", "1280")
	cfg.Set("hw.lcd.height", "720")
	inst := &avd.Instance{Dir: t.TempDir(), Config: cfg}
	path := filepath.Join(inst.Dir, "hardware-qemu.ini")
	for _, tc := range []struct {
		width, height, initial string
		want                   int
	}{
		{"720", "1280", "portrait", 0},  // config.ini already describes the next boot
		{"1280", "720", "landscape", 3}, // wide canvas, portrait requested at launch
	} {
		hw := "hw.lcd.width = " + tc.width + "\nhw.lcd.height = " + tc.height + "\nhw.initialOrientation = " + tc.initial
		if err := os.WriteFile(path, []byte(hw), 0600); err != nil {
			t.Fatal(err)
		}
		if got := BootUserRotation(inst, avd.OrientationPortrait); got != tc.want {
			t.Errorf("%sx%s: got %d, want %d", tc.width, tc.height, got, tc.want)
		}
	}
}

func TestUserRotationFor(t *testing.T) {
	for _, tc := range []struct {
		orientation         string
		width, height, want int
	}{
		{"portrait", 720, 1280, 0},
		{"landscape", 720, 1280, 1},
		{"portrait", 1280, 720, 3},
		{"landscape", 1280, 720, 0},
	} {
		if got := userRotationFor(tc.orientation, tc.width, tc.height); got != tc.want {
			t.Errorf("%s on %dx%d: got %d, want %d", tc.orientation, tc.width, tc.height, got, tc.want)
		}
	}
}

func TestParseRotation(t *testing.T) {
	if got := parseRotation("mDisplayRotation=ROTATION_0\r\nBroken pipe\r\n"); got != "ROTATION_0" {
		t.Errorf("rotation = %q", got)
	}
	if got := parseRotation("Broken pipe\n  mDisplayRotation=ROTATION_90\n"); got != "ROTATION_90" {
		t.Errorf("rotation = %q", got)
	}
	if got := parseRotation(""); got != "读不到" {
		t.Errorf("empty rotation = %q", got)
	}
}
