//go:build windows

package ui

import (
	"modavd/internal/emu"
	"modavd/internal/errs"
	"net/http"
	"testing"
)

func TestHostFrameGenerationSettingsHTTP(t *testing.T) {
	h := newHarness(t, nil)
	for _, on := range []bool{true, false} {
		var r emu.UpdateResult
		expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"host_frame_generation": on}), http.StatusOK, &r)
		if r.Applied["host_frame_generation"] != on || r.Instance.Config.HostFrameGeneration != on {
			t.Fatalf("host frame generation response: %+v", r)
		}
	}
	expectError(t, h.do("PATCH", "/api/instances/3", `{"host_frame_generation":"yes"}`), http.StatusBadRequest, errs.InvalidArgument)
}
