package precheck

import (
	"strings"
	"testing"

	"modavd/internal/gpudriver"
)

func TestDriverTooOld(t *testing.T) {
	kind := func(v int) *int { return &v }
	nvidia := func(major, minor uint32) vkProbeDevice {
		return vkProbeDevice{Name: "NVIDIA GeForce GTX 750 Ti", Type: kind(2), APIVersion: "1.3.224",
			VendorID: gpudriver.NVIDIA, DriverVersion: major<<22 | minor<<14}
	}
	card := func(vendor uint32, typ int, api string) vkProbeDevice {
		return vkProbeDevice{Name: "GPU", Type: kind(typ), APIVersion: api, VendorID: vendor, DriverVersion: 1}
	}
	unreported := nvidia(0, 0)
	for _, c := range []struct {
		name    string
		devices []vkProbeDevice
		want    string
	}{
		{"nvidia old", []vkProbeDevice{nvidia(526, 47)},
			"NVIDIA GeForce GTX 750 Ti 的显卡驱动过旧（当前 526.47），需要更新到 553.35 或以上"},
		{"nvidia just below", []vkProbeDevice{nvidia(553, 34)}, "553.34"},
		{"nvidia at the floor", []vkProbeDevice{nvidia(553, 35)}, ""},
		{"nvidia newer major, lower minor", []vkProbeDevice{nvidia(560, 1)}, ""},
		{"nvidia version not reported", []vkProbeDevice{unreported}, ""},
		{"amd old", []vkProbeDevice{card(gpudriver.AMD, 2, "1.2.196")}, "Adrenalin 22.2.1 或以上"},
		{"amd at the floor", []vkProbeDevice{card(gpudriver.AMD, 2, "1.3.0")}, ""},
		{"intel old", []vkProbeDevice{card(gpudriver.Intel, 1, "1.3.239")}, "101.4255 或以上"},
		{"intel at the floor", []vkProbeDevice{card(gpudriver.Intel, 1, "1.3.240")}, ""},
		{"the discrete card is judged, not the old integrated one",
			[]vkProbeDevice{card(gpudriver.Intel, 1, "1.2.0"), nvidia(580, 0)}, ""},
		{"an old discrete card counts although the integrated one is fine",
			[]vkProbeDevice{card(gpudriver.Intel, 1, "1.3.280"), nvidia(526, 47)}, "526.47"},
		{"unknown vendor", []vkProbeDevice{card(0x5143, 1, "1.1.0")}, ""},
		{"none", nil, ""},
	} {
		r, refused := driverTooOld(c.devices)
		got := ""
		if refused {
			got = r.Message()
		}
		if (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	it := vulkanItemFromProbe(vkProbe{Loaded: true, Devices: []vkProbeDevice{nvidia(526, 47)}})
	if it.OK == nil || *it.OK || it.Blocking || !strings.Contains(it.Advice, "显卡厂商官网") {
		t.Errorf("item = %+v", it)
	}
}
