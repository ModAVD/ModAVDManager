//go:build darwin || linux

package posix

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestFreeSpaceForExistingAndPlannedPaths(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.ini")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	planned := filepath.Join(dir, "new", "disk.img")
	for _, path := range []string{dir, file, planned} {
		if _, err := DiskFreeForPath(path); err != nil {
			t.Fatalf("space at %q: %v", path, err)
		}
	}
	if _, err := AvailableBytes(planned); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("strict check accepted a missing path: %v", err)
	}
	child := filepath.Join(file, "child")
	if _, err := DiskFreeForPath(child); !errors.Is(err, syscall.ENOTDIR) || strings.Count(err.Error(), child) != 1 {
		t.Fatal("expected a single path and the underlying errno", err)
	}
}
