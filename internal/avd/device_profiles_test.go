package avd

import (
	"regexp"
	"testing"
)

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
