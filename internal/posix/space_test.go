//go:build darwin || linux

package posix

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFreeSpaceForExistingAndPlannedPaths(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.ini")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	opened, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	if _, err := AvailableBytesAt(opened); err != nil {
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
	if _, err := DiskFreeForPath(filepath.Join(file, "child")); err == nil {
		t.Fatal("ignored a non-directory component")
	}
	if bytes, err := availableBytes(dir, 0, 4096); err != nil || bytes != 0 {
		t.Fatal("full filesystem", bytes, err)
	}
	if bytes, err := availableBytes(dir, 7, 512); err != nil || bytes != 3584 {
		t.Fatal("byte count", bytes, err)
	}
	for _, size := range []uint64{0, 4096} {
		if _, err := availableBytes(dir, ^uint64(0), size); err == nil {
			t.Fatal("accepted zero block size or overflow", size)
		}
	}
}
