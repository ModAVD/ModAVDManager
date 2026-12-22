//go:build windows

package ui

import (
	"context"
	"net/http"
	"testing"

	"modavd/internal/emu"
)

func (b fakeBackend) UnityRefreshStatus(_ context.Context, i int, pkg string) (emu.UnityRefreshInfo, error) {
	return emu.UnityRefreshInfo{Index: i, Available: true, Enabled: true, Target: 240, State: "ready", Message: pkg}, nil
}
func (b fakeBackend) SetUnityRefresh(_ context.Context, i int, enabled bool) (emu.UnityRefreshInfo, error) {
	return emu.UnityRefreshInfo{Index: i, Available: true, Enabled: enabled, Target: 240, State: "ready"}, nil
}
func (b fakeBackend) TestUnityRefresh(_ context.Context, i int, pkg string, confirmed bool) (emu.UnityRefreshInfo, error) {
	return emu.UnityRefreshInfo{Index: i, Available: confirmed, State: "observed", Message: pkg}, nil
}
func (b fakeBackend) PrepareUnityRefresh(_ context.Context, i int, confirmed bool) (emu.UnityRefreshInfo, error) {
	return emu.UnityRefreshInfo{Index: i, Available: confirmed, Enabled: true, State: "ready"}, nil
}
func TestUnityRefreshSettingHonorsUpdateAdmission(t *testing.T) {
	h := newHarness(t, nil)
	h.s.handingOff.Store(true)
	response := h.do("POST", "/api/instances/3/unity-refresh", map[string]bool{"enabled": false})
	expectError(t, response, http.StatusConflict, "busy")
}
func TestUnityRefreshRoutes(t *testing.T) {
	h := newHarness(t, nil)
	var status emu.UnityRefreshInfo
	expect(t, h.do("GET", "/api/instances/3/unity-refresh?package=org.example.app", nil), http.StatusOK, &status)
	if !status.Enabled || status.Index != 3 || status.Message != "org.example.app" {
		t.Fatal(status)
	}
	expect(t, h.do("POST", "/api/instances/3/unity-refresh", map[string]bool{"enabled": false}), http.StatusOK, &status)
	if status.Enabled {
		t.Fatal(status)
	}
	response := h.do("POST", "/api/instances/3/unity-refresh/test", map[string]any{"package": "org.example.app"})
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatal(response.StatusCode)
	}
	var job jobView
	expect(t, h.do("POST", "/api/instances/3/unity-refresh/test", map[string]any{"package": "org.example.app", "confirmed": true}), http.StatusAccepted, &job)
	if job.Kind != kindUnityRefresh || job.Index != 3 || !bootJob(job.Kind) {
		t.Fatal(job)
	}
	done := h.waitJob(job.ID, stateIs(stateDone))
	res, ok := done.Result.(map[string]any)
	if !ok || res["message"] != "org.example.app" || res["state"] != "observed" {
		t.Fatal(done)
	}
	expectError(t, h.do("POST", "/api/instances/3/unity-refresh/prepare", map[string]bool{"confirmed": false}), http.StatusBadRequest, "invalid_argument")
	expect(t, h.do("POST", "/api/instances/3/unity-refresh/prepare", map[string]bool{"confirmed": true}), http.StatusAccepted, &job)
	if job.Kind != kindUnityRefreshPrepare || job.Index != rootJobIndex || !sdkJob(job.Kind) {
		t.Fatal(job)
	}
	h.waitJob(job.ID, stateIs(stateDone))

}

func TestUnityRefreshAllowsStopButNotConflictingJobs(t *testing.T) {
	active := &job{view: jobView{Kind: kindUnityRefresh, Index: 3, State: stateRunning}}
	table := jobTable{list: []*job{active}}
	if table.busyWith(kindStop, 3) != nil {
		t.Fatal("stop must coordinate cleanup")
	}
	if table.busyWith(kindStart, 3) != active || table.busyWith(kindSettings, 3) != active {
		t.Fatal("conflicting action allowed")
	}
	if table.busyWith(kindStart, 4) != nil {
		t.Fatal("other instance blocked")
	}
}
