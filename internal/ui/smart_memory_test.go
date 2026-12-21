//go:build windows

package ui

import (
	"net/http"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

func TestSmartMemorySettingsHTTP(t *testing.T) {
	h := newHarness(t, nil)
	for _, on := range []bool{true, false} {
		var r emu.UpdateResult
		expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"smart_memory_optimization": on}), http.StatusOK, &r)
		if r.Applied["smart_memory_optimization"] != on || r.Instance.Config.SmartMemoryOptimization != on || r.AppliesNextBoot {
			t.Fatalf("switch response: %+v", r)
		}
	}
	expectError(t, h.do("PATCH", "/api/instances/3", `{"smart_memory_optimization":"yes"}`), http.StatusBadRequest, errs.InvalidArgument)
}
