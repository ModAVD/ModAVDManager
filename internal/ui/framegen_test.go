//go:build windows

package ui

import (
	"context"
	"net/http"
	"testing"

	"modavd/internal/components"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/framegen"
)

func (f *fakeDiag) FetchFrameGen(_ context.Context, id string, _ func(DiagProgress)) (*components.FrameGenResult, error) {
	if _, ok := framegen.RuntimeOf(id); !ok {
		return nil, errs.New(errs.InvalidArgument, "补帧组件只能是 fsr、xess 或 dlss")
	}
	return &components.FrameGenResult{Root: fakeRoot.Root, Runtime: components.FrameGenRuntime{ID: id, Ready: true}}, nil
}

func (f *fakeDiag) FrameGenCapabilities(context.Context) (map[string]framegen.Capability, error) {
	return map[string]framegen.Capability{framegen.DLSS: {Available: true, MaxMultiplier: 4}}, nil
}

func TestFrameGenerationHTTP(t *testing.T) {
	h := diagHarness(t, &fakeDiag{}, nil)
	var j jobView
	expect(t, h.do("POST", "/api/components/fetch-framegen", map[string]any{"id": "dlss"}), http.StatusAccepted, &j)
	if j.Kind != kindFrameGenFetch || j.Index != rootJobIndex {
		t.Fatalf("job: %+v", j)
	}
	if done := h.waitJob(j.ID, stateIs(stateDone)); done.State != stateDone {
		t.Fatalf("download: %+v", done)
	}
	expect(t, h.do("POST", "/api/components/fetch-framegen", map[string]any{"id": "other"}), http.StatusAccepted, &j)
	if done := h.waitJob(j.ID, stateIs(stateFailed)); done.State != stateFailed {
		t.Fatalf("unknown runtime: %+v", done)
	}
	var caps struct {
		Capabilities map[string]framegen.Capability
	}
	expect(t, h.do("GET", "/api/components/framegen-capabilities", nil), http.StatusOK, &caps)
	if caps.Capabilities[framegen.DLSS].MaxMultiplier != 4 {
		t.Fatalf("capabilities: %+v", caps)
	}
}

func TestFrameGenerationSettingsHTTP(t *testing.T) {
	h := newHarness(t, nil)
	var r emu.UpdateResult
	expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"frame_generation": "fsr", "frame_multiplier": 2, "super_resolution": "1440p"}), http.StatusOK, &r)
	if c := r.Instance.Config; c.FrameGeneration != "fsr" || c.FrameMultiplier != 2 || c.SuperResolution != "1440p" || r.Applied["super_resolution"] != "1440p" {
		t.Fatalf("settings: %+v", r)
	}
	expectError(t, h.do("PATCH", "/api/instances/3", map[string]any{"frame_multiplier": 9}), http.StatusBadRequest, errs.InvalidArgument)
}
