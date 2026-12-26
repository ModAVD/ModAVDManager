package cli

import (
	"testing"

	"modavd/internal/avd"
)

func TestDeviceProfileCLI(t *testing.T) {
	if _, err := parseArgs([]string{"device-options", "2", "--json"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{avd.DefaultDeviceProfile, "oneplus-15"} {
		inv, err := parseArgs([]string{"set", "2", "--device-profile=" + id})
		if err != nil {
			t.Fatal(err)
		}
		req, err := buildUpdateRequest(inv)
		if err != nil || req.DeviceProfile == nil || *req.DeviceProfile != id || req.FPS != nil || req.CPU != nil {
			t.Fatalf("unexpected profile request: %+v, %v", req, err)
		}
	}
}

func TestIndependentDeviceNameFlags(t *testing.T) {
	inv, err := parseArgs([]string{"set", "2", "--soc-model=", "--gl-renderer=Adreno (TM) 840", "--soc-manufacturer=QTI"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := buildUpdateRequest(inv)
	if err != nil || req.SoCModel == nil || *req.SoCModel != "" || req.GLVendor != nil || req.DeviceProfile != nil || req.GLRenderer == nil || *req.GLRenderer != "Adreno (TM) 840" || req.SoCManufacturer == nil || *req.SoCManufacturer != "QTI" {
		t.Fatalf("request = %+v, err = %v", req, err)
	}
}
