//go:build windows

package ui

import (
	"modavd/internal/emu"
	"modavd/internal/errs"
	"net/http"
	"testing"
)

func TestNextDeviceOptionsHTTP(t *testing.T) {
	h := newHarness(t, nil)
	var opts emu.DeviceOptions
	expect(t, h.do("GET", "/api/instances/3/device-options", nil), http.StatusOK, &opts)
	if !opts.ProfileAvailable || len(opts.DeviceProfiles) == 0 || opts.DeviceProfiles[0].ID != "pixel-11-pro" {
		t.Fatal(opts)
	}
	expectError(t, h.do("GET", "/api/instances/9/device-options", nil), http.StatusNotFound, errs.NotFound)
	for _, id := range []string{"xiaomi-18", "default"} {
		var result emu.UpdateResult
		expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"device_profile": id}), http.StatusOK, &result)
		if result.Applied["device_profile"] != id || result.Instance.Config.DeviceProfile != id {
			t.Fatalf("profile not returned: %+v", result)
		}
	}
}
