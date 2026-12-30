package avd

import (
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestDeviceProfilesPerPlatform(t *testing.T) {
	const id = "iqoo-13"
	others := deviceProfiles(false)
	linux := deviceProfiles(true)
	if !slices.Equal(linux[:len(others)], others) || len(linux) != len(others)+1 {
		t.Fatalf("Linux must only add %s at the end: %+v", id, linux)
	}
	if want := (DeviceProfile{id, "iQOO 13", "vivo", "vivo", "V2408A"}); linux[len(others)] != want {
		t.Fatalf("got %+v, want %+v", linux[len(others)], want)
	}
	if !slices.Equal(DeviceProfiles(), deviceProfiles(runtime.GOOS == "linux")) {
		t.Fatal("wrong list for this platform")
	}
	if _, ok := LookupDeviceProfile(id); ok != (runtime.GOOS == "linux") {
		t.Fatalf("%s selectable: %t", id, ok)
	}
	for _, onLinux := range []bool{false, true} {
		presets := deviceNamePresets(onLinux)
		if len(presets) != len(deviceProfiles(onLinux)) {
			t.Fatalf("linux=%t: %d hardware presets", onLinux, len(presets))
		}
		for _, p := range deviceProfiles(onLinux) {
			if names, ok := presets[p.ID]; !ok || names.Validate() != nil || strings.Count(names.BootArgs(), " modavd.") != 4 {
				t.Errorf("%q has incomplete names", p.ID)
			}
		}
	}
	want := []string{"QTI", "SM8750", "Qualcomm", "Adreno (TM) 830"}
	for i, f := range deviceNamePresets(true)[id].Fields() {
		if f.Value == nil || *f.Value != want[i] {
			t.Errorf("unexpected %s, want %q", f.Key, want[i])
		}
	}
}

func TestNextDeviceProfiles(t *testing.T) {
	ids := map[string]bool{}
	valid := regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")
	want := []string{"pixel-11-pro", "galaxy-s26-ultra", "xiaomi-18", "oneplus-15", "galaxy-a57-5g", "redmi-note-17", "galaxy-a18", "galaxy-a08"}
	profiles := DeviceProfiles()
	for i, p := range profiles {
		if !valid.MatchString(p.ID) || ids[p.ID] || p.Name == "" || p.Manufacturer == "" || p.Brand == "" || p.Model == "" {
			t.Fatalf("invalid or duplicate preset: %+v", p)
		}
		if i < len(want) && p.ID != want[i] {
			t.Fatalf("preset %d = %q, want %q", i, p.ID, want[i])
		}
		ids[p.ID] = true
	}
	for _, id := range []string{"pixel-8", "pixel-9-pro", "galaxy-s24-ultra", "xiaomi-14", "oneplus-12"} {
		if !ids[id] {
			t.Errorf("old preset %s is no longer readable", id)
		}
	}
	for _, id := range []string{"", "default", "x; reboot"} {
		if _, ok := LookupDeviceProfile(id); ok {
			t.Errorf("unexpected selectable preset %q", id)
		}
	}
}
