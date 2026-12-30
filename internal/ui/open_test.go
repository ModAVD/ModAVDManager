package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"modavd/internal/root"
	"modavd/internal/testutil"
)

// TestOpenFollowsCapabilities: on this computer an address or a folder is opened exactly when capabilities says so.
func TestOpenFollowsCapabilities(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	caps := root.CurrentPlatform().Capabilities()
	for _, tc := range []struct {
		what, target string
		declared     bool
	}{
		{"root", r.Dir, caps.OpenFolders},
		{"logs", r.LogsDir(), caps.OpenFolders},
		{"homepage", homepageURL, caps.OpenFolders},
		{"uncertified", "https://www.google.com/android/uncertified/", caps.OpenFolders},
		{"windows-features", windowsFeatures(), caps.WindowsFeatures},
	} {
		t.Run(tc.what, func(t *testing.T) {
			var opened []string
			s := &server{root: r, openPath: func(target string) error { opened = append(opened, target); return nil }}
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/open", strings.NewReader(`{"what":"`+tc.what+`"}`))
			req.Header.Set("Content-Type", "application/json")
			s.handleOpen(w, req)
			if !tc.declared {
				if w.Code != http.StatusUnprocessableEntity || len(opened) != 0 {
					t.Fatalf("got %d %s, opened %q", w.Code, w.Body, opened)
				}
				return
			}
			if w.Code != http.StatusOK || len(opened) != 1 || !strings.HasPrefix(opened[0], strings.TrimSuffix(tc.target, "/")) {
				t.Fatalf("got %d %s, opened %q", w.Code, w.Body, opened)
			}
		})
	}
}
