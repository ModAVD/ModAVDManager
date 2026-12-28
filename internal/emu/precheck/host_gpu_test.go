package precheck

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestHostGPUDevicesFromProbeFiltersDeduplicatesAndKeepsRawIndex(t *testing.T) {
	typed := func(n int) *int { return &n }
	nvidia, intel := strings.Repeat("a", 32), strings.Repeat("b", 32)
	res := vkProbe{Devices: []vkProbeDevice{
		{Name: "NVIDIA GeForce RTX", Type: typed(2), VendorID: 0x10de, DeviceID: 0x28e0, DeviceUUID: nvidia, Index: 0},
		{Name: "Intel Graphics", Type: typed(1), VendorID: 0x8086, DeviceID: 0xa788, DeviceUUID: intel, Index: 1},
		{Name: "Intel Graphics", Type: typed(1), VendorID: 0x8086, DeviceID: 0xa788, DeviceUUID: intel, Index: 2},
		{Name: "Intel Graphics", Type: typed(1), VendorID: 0x8086, DeviceID: 0xa788, DeviceUUID: intel, Index: 3},
		{Name: "Intel Graphics", Type: typed(1), VendorID: 0x8086, DeviceID: 0xa788, DeviceUUID: intel, Index: 4},
		{Name: "Software CPU", Type: typed(4), Index: 5},
		{Name: "Virtual GPU", Type: typed(3), Index: 6},
		{Name: "Other", Type: typed(0), Index: 7},
		{Name: "Unknown type", Type: nil, Index: 8},
	}}
	got := hostGPUDevicesFromProbe(res)
	if len(got) != 2 {
		t.Fatalf("devices = %+v", got)
	}
	if got[0].Index != 0 || got[0].Name != "NVIDIA GeForce RTX" || got[0].Key != "vk:10de:28e0:"+nvidia {
		t.Fatalf("NVIDIA = %+v", got[0])
	}
	if got[1].Index != 1 || got[1].Name != "Intel Graphics" || got[1].Key != "vk:8086:a788:"+intel {
		t.Fatalf("Intel = %+v", got[1])
	}
}

func TestHostGPUDevicesFromProbeSameNameAndFallback(t *testing.T) {
	typed := func(n int) *int { return &n }
	a, b := strings.Repeat("1", 32), strings.Repeat("2", 32)
	dual := []vkProbeDevice{
		{Name: "Dual GPU", Type: typed(2), VendorID: 0x10de, DeviceID: 0x1234, DeviceUUID: a, Index: 0},
		{Name: "Dual GPU", Type: typed(2), VendorID: 0x10de, DeviceID: 0x1234, DeviceUUID: b, Index: 1},
	}
	got := hostGPUDevicesFromProbe(vkProbe{Devices: dual})
	if len(got) != 2 || got[0].Name == got[1].Name || !strings.HasPrefix(got[0].Name, "Dual GPU (") || !strings.HasPrefix(got[1].Name, "Dual GPU (") {
		t.Fatalf("dual = %+v", got)
	}
	if got[0].Key == got[1].Key || got[0].Index != 0 || got[1].Index != 1 {
		t.Fatalf("dual keys/index = %+v", got)
	}

	legacy := []vkProbeDevice{
		{Name: "Legacy iGPU", Type: typed(1), VendorID: 0x8086, DeviceID: 0x1234, Index: 3},
		{Name: "Legacy iGPU", Type: typed(1), VendorID: 0x8086, DeviceID: 0x1234, Index: 4},
	}
	one := hostGPUDevicesFromProbe(vkProbe{Devices: legacy})
	if len(one) != 1 || one[0].Index != 3 {
		t.Fatalf("legacy = %+v", one)
	}
	wantKey := "vk:8086:1234:name:" + hex.EncodeToString([]byte("Legacy iGPU"))
	if one[0].Key != wantKey {
		t.Fatalf("legacy key = %q, want %q", one[0].Key, wantKey)
	}
}
