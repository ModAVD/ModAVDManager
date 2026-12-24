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

func TestHostFrameGenerationBackendHTTP(t *testing.T) {
	h := newHarness(t, nil)
	for _, backend := range []string{"fsr", "xess", "off"} {
		var r emu.UpdateResult
		expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"host_frame_generation_backend": backend}), http.StatusOK, &r)
		if r.Instance.Config.HostFrameGenerationBackend != backend || r.Applied["host_frame_generation_backend"] != backend || len(r.Instance.Config.HostFrameGenerationBackends) != 2 {
			t.Fatalf("selection failed: %+v", r)
		}
	}
}

func TestHostGraphicsAndTranslatorSingleHTTPUpdate(t *testing.T) {
	h := newHarness(t, nil)
	var r emu.UpdateResult
	expect(t, h.do("PATCH", "/api/instances/3", map[string]any{
		"next_translator":                  "digitalis",
		"host_frame_generation_backend":    "dlss",
		"host_frame_generation_multiplier": 6,
		"host_super_resolution":            "1440p",
	}), http.StatusOK, &r)
	cfg := r.Instance.Config
	if cfg.NextTranslator != "digitalis" || !cfg.HostFrameGeneration ||
		cfg.HostFrameGenerationBackend != "dlss" || cfg.HostFrameGenerationMultiplier != 6 ||
		cfg.HostSuperResolution != "1440p" {
		t.Fatalf("combined response: %+v", r)
	}
}
