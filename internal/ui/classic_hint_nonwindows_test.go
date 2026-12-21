//go:build !windows

package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/host"
)

func TestClassicMigrationHintRejectedOnNonWindows(t *testing.T) {
	settings := t.TempDir()
	t.Setenv("HOME", settings)
	t.Setenv("XDG_CONFIG_HOME", settings)
	req := httptest.NewRequest(http.MethodPost, "/api/classic-migration-hint", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	(&server{}).handleClassicMigrationHint(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want %d", w.Code, http.StatusNotFound)
	}
	if _, err := os.Stat(filepath.Join(host.UserSettingsDir(), classicMigrationHintFile)); !os.IsNotExist(err) {
		t.Fatalf("non-Windows request unexpectedly touched the Manager preference: %v", err)
	}
}
