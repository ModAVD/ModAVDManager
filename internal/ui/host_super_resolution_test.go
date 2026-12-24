//go:build windows

package ui

import (
	"net/http"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

func TestHostSuperResolutionSettingsHTTP(t *testing.T) {
	h := newHarness(t, nil)
	for _, target := range []string{"1080p", "1440p", "2160p", "off"} {
		var r emu.UpdateResult
		expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"host_super_resolution": target}), http.StatusOK, &r)
		if r.Applied["host_super_resolution"] != target || r.Instance.Config.HostSuperResolution != target || !r.Instance.Config.HostSuperResolutionAvailable || r.AppliesNextBoot {
			t.Fatalf("SR response: %+v", r)
		}
	}
	var r emu.UpdateResult
	expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"host_frame_generation_multiplier": 2}), http.StatusOK, &r)
	if r.Instance.Config.HostFrameGenerationMultiplier != 2 {
		t.Fatalf("multiplier response: %+v", r)
	}
	expectError(t, h.do("PATCH", "/api/instances/3", map[string]any{"host_super_resolution": 1440}), http.StatusBadRequest, errs.InvalidArgument)
}
