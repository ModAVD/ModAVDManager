//go:build windows

package ui

import (
	"context"
	"net/http"
	"testing"

	"modavd/internal/emu"
)

func (b fakeBackend) AppRoot(ctx context.Context, i int, action string) (*emu.AppRootStatus, error) {
	a := &emu.AppRootStatus{Index: i, Setting: action, Enabled: action == "on"}
	if action == "status" {
		present := true
		a.ManagerInstalled = &present
	}
	return a, nil
}
func TestAppRootJob(t *testing.T) {
	h := newHarness(t, nil)
	for _, enabled := range []bool{false, true} {
		var j jobView
		expect(t, h.do("POST", "/api/instances/3/app-root", map[string]bool{"enabled": enabled}), http.StatusAccepted, &j)
		if j.Kind != kindAppRoot || j.Index != 3 || !bootJob(j.Kind) {
			t.Fatal(j)
		}
		done := h.waitJob(j.ID, stateIs(stateDone))
		if res, ok := done.Result.(map[string]any); !ok || res["enabled"] != enabled {
			t.Fatal(done)
		}
	}
}

func TestP3AppRootStatusReadOnly(t *testing.T) {
	h := newHarness(t, nil)
	var result emu.AppRootStatus
	expect(t, h.do("GET", "/api/instances/3/app-root", nil), http.StatusOK, &result)
	if result.Setting != "status" || result.Index != 3 || result.Enabled || result.ManagerInstalled == nil || !*result.ManagerInstalled {
		t.Fatalf("unexpected status: %+v", result)
	}
}
