package precheck

import "testing"

func TestGPUVendorID(t *testing.T) {
	probe := func(devices string) []vkProbeDevice {
		return parseProbeOutput([]byte(`{"loaded":true,"result":0,"devices":[`+devices+`]}`), 0, nil).Devices
	}
	const cpu, integrated, discrete = `{"type":4,"vendorId":65541}`, `{"type":1,"vendorId":32902}`, `{"type":2,"vendorId":4318}`
	for devices, want := range map[string]uint32{
		"":                                      0,
		cpu:                                     0,
		cpu + "," + integrated:                  0x8086,
		integrated + "," + discrete:             0x10DE,
		discrete + "," + integrated + "," + cpu: 0x10DE,
	} {
		if got := gpuVendorID(probe(devices)); got != want {
			t.Errorf("%s: %#x, want %#x", devices, got, want)
		}
	}
}

func TestAMDIntegratedOnly(t *testing.T) {
	const cpu, amdIntegrated, amdDiscrete, intel = `{"type":4,"vendorId":65541}`, `{"type":1,"vendorId":4098}`, `{"type":2,"vendorId":4098}`, `{"type":1,"vendorId":32902}`
	for devices, want := range map[string]bool{
		"":                                false,
		cpu:                               false,
		amdIntegrated:                     true,
		cpu + "," + amdIntegrated:         true,
		amdDiscrete:                       false,
		amdIntegrated + "," + amdDiscrete: false,
		intel:                             false,
		`{"vendorId":4098}`:               false,
	} {
		got := amdIntegratedOnly(parseProbeOutput([]byte(`{"loaded":true,"result":0,"devices":[`+devices+`]}`), 0, nil).Devices)
		if got != want {
			t.Errorf("%s: %v, want %v", devices, got, want)
		}
	}
}
