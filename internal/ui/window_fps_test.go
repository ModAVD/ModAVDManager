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

func TestNextInstallerHTTP(t *testing.T) {
	h := newHarness(t, nil)
	var r emu.UpdateResult
	expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"next_installer": "installerx"}), http.StatusOK, &r)
	if r.Applied["next_installer"] != "installerx" || r.Instance.Config.NextInstaller != "installerx" {
		t.Fatalf("installer response: %+v", r)
	}
}

func TestNextTranslatorHTTP(t *testing.T) {
	h := newHarness(t, nil)
	var r emu.UpdateResult
	expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"next_translator": "google"}), http.StatusOK, &r)
	if r.Applied["next_translator"] != "google" || r.Instance.Config.NextTranslator != "google" {
		t.Fatalf("translator response: %+v", r)
	}
}

func TestCCDHTTP(t *testing.T) {
	h := newHarness(t, nil)
	for _, bad := range []string{"0", "true", "null", `""`, `["1"]`} {
		expectError(t, h.do("PATCH", "/api/instances/3", `{"cpu":2,"ccd_affinity":`+bad+`}`), http.StatusBadRequest, errs.InvalidArgument)
	}
	for _, mode := range []string{"off", "0", "1", "balanced", "auto"} {
		var r emu.UpdateResult
		expect(t, h.do("PATCH", "/api/instances/3", map[string]any{"ccd_affinity": mode}), http.StatusOK, &r)
		if r.Applied["ccd_affinity"] != mode || r.Instance.Config.CCDAffinity != mode || len(r.Applied) != 1 {
			t.Fatalf("bad CCD patch: %+v", r)
		}
	}
}
