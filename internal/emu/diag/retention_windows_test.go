//go:build windows

package diag

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiagnosticDirectoryGuardAllowsChildRename(t *testing.T) {
	dir := t.TempDir()
	info, err := snapshotLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := holdDiagnosticDirectory(dir, info)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	first := filepath.Join(dir, "stage")
	if err := os.WriteFile(first, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(first, filepath.Join(dir, "published")); err != nil {
		t.Fatal("directory guard blocked child publish", err)
	}
	if err := os.Rename(dir, dir+"-replaced"); err == nil {
		guard.Close()
		os.Rename(dir+"-replaced", dir)
		t.Fatal("directory identity could be replaced while guarded")
	}
}
