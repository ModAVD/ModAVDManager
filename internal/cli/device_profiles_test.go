package cli

import (
	"testing"

	"modavd/internal/avd"
	"modavd/internal/emu"
	"modavd/internal/errs"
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

func TestSettingFlagsThatTheAPIHas(t *testing.T) {
	for _, tc := range []struct {
		arg string
		ok  func(emu.UpdateRequest) bool // nil: refused
	}{
		{"--graphics-backend=OpenGL", func(r emu.UpdateRequest) bool { return r.GraphicsBackend != nil && *r.GraphicsBackend == "opengl" }},
		{"--graphics-backend=vulkan", func(r emu.UpdateRequest) bool { return r.GraphicsBackend != nil && *r.GraphicsBackend == "vulkan" }},
		{"--graphics-backend=auto", nil},
		{"--graphics-backend=", nil},
		{"--show-window-fps=on", func(r emu.UpdateRequest) bool { return r.ShowWindowFPS != nil && *r.ShowWindowFPS }},
		{"--show-window-fps=OFF", func(r emu.UpdateRequest) bool { return r.ShowWindowFPS != nil && !*r.ShowWindowFPS }},
		{"--show-window-fps=yes", nil},
		{"--smart-memory-optimization=on", func(r emu.UpdateRequest) bool { return r.SmartMemoryOptimization != nil && *r.SmartMemoryOptimization }},
		{"--smart-memory-optimization=off", func(r emu.UpdateRequest) bool { return r.SmartMemoryOptimization != nil && !*r.SmartMemoryOptimization }},
		{"--smart-memory-optimization=1", nil},
	} {
		inv, err := parseArgs([]string{"set", "2", tc.arg})
		if err != nil {
			t.Fatal(err)
		}
		req, err := buildUpdateRequest(inv)
		if tc.ok == nil {
			if errs.CodeOf(err) != errs.InvalidArgument {
				t.Errorf("%s: %v", tc.arg, err)
			}
		} else if err != nil || !tc.ok(req) {
			t.Errorf("%s: %+v, %v", tc.arg, req, err)
		}
	}
}
