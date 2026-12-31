//go:build !windows

package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestShortcutNeedsWindows(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	desk := testutil.TempDir(t)
	s := &server{root: r, shortcuts: desktopShortcuts, desktopDir: func() (string, string) { return desk, "" }}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/instances/1/shortcut", strings.NewReader(`{"app":"com.example.app"}`))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("i", "1")
	s.handleShortcut(w, req)
	var response struct{ Error errorBody }
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusUnprocessableEntity || response.Error.Code != errs.Unsupported {
		t.Errorf("status=%d, response=%s", w.Code, w.Body.String())
	}
	if entries, err := os.ReadDir(desk); err != nil || len(entries) != 0 {
		t.Errorf("desktop changed: entries=%v, error=%v", entries, err)
	}
}
