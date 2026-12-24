package emu

import (
	"testing"

	"modavd/internal/instsettings"
)

// TestNextWiFiEnabled: the second NIC is only of use to a boot that carries the KernelSU module.
func TestNextWiFiEnabled(t *testing.T) {
	on := instsettings.Defaults()
	off, stock := on, on
	off.NextWiFi = "off"
	stock.NextKernelSU = "off"
	for _, c := range []struct {
		name     string
		modules  bool
		settings instsettings.Settings
		ramdisk  string
		want     bool
	}{
		{"default", true, on, "rd.img", true},
		{"next_wifi off", true, off, "rd.img", false},
		{"KernelSU off", true, stock, "rd.img", false},
		{"no modules", false, on, "rd.img", false},
		{"no ramdisk", true, on, "", false},
	} {
		if got := (&Manager{}).nextWiFiEnabled(c.modules, c.settings, c.ramdisk); got != c.want {
			t.Errorf("%s: %t, want %t", c.name, got, c.want)
		}
	}
}
