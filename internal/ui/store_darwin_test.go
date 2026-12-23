//go:build darwin && arm64

package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type unreadStoreUpload struct{ t *testing.T }

func (b unreadStoreUpload) Read([]byte) (int, error) {
	b.t.Fatal("read unsupported upload")
	return 0, nil
}

func TestRefuseStandaloneStoreBeforeUpload(t *testing.T) {
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/components/import-playstore", unreadStoreUpload{t})
	(&server{}).handleImportPlayStore(w, req)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "unsupported") {
		t.Fatalf("response: %d %s", w.Code, w.Body)
	}
}
