//go:build windows

package ui

import (
	"modavd/internal/emu"
	"modavd/internal/errs"
	"net/http"
	"testing"
)

func TestWindowFPSSettingsHTTP(t *testing.T) {
	h := newHarness(t, nil)
	for _, on := range []bool{true, false} {
		var r emu.UpdateResult
		expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"show_window_fps": on}), http.StatusOK, &r)
		if r.Applied["show_window_fps"] != on || r.Instance.Config.ShowWindowFPS != on {
			t.Fatalf("window FPS switch response: %+v", r)
		}
	}
	expectError(t, h.do("PATCH", "/api/instances/3", `{"show_window_fps":"yes"}`), http.StatusBadRequest, errs.InvalidArgument)
}
