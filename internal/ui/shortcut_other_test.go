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
	for _, body := range []string{`{"app":"com.example.app"}`, `{not JSON`} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/instances/1/shortcut", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("i", "1")
		s.handleShortcut(w, req)
		var response struct{ Error errorBody }
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusUnprocessableEntity || response.Error.Code != errs.Unsupported {
			t.Errorf("%s: status=%d, response=%s", body, w.Code, w.Body.String())
		}
	}
	if entries, err := os.ReadDir(desk); err != nil || len(entries) != 0 {
		t.Errorf("desktop changed: entries=%v, error=%v", entries, err)
	}
}
