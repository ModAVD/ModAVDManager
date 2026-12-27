//go:build windows && amd64

package root

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/errs"
)

func TestStorageDestinationVolume(t *testing.T) {
	r := newRoot(t)
	parent := t.TempDir()
	original := storageVolumeFileSystem
	t.Cleanup(func() { storageVolumeFileSystem = original })
	var name string
	var probeErr error
	storageVolumeFileSystem = func(path string) (string, error) {
		if path != parent {
			t.Fatalf("probed %q, want destination %q", path, parent)
		}
		return name, probeErr
	}
	for _, name = range []string{"NTFS", "ReFS", "ntfs", "REFS"} {
		if got, err := r.StorageParent(parent); err != nil || got != parent {
			t.Fatalf("%s: got %q, %v", name, got, err)
		}
	}
	for _, name = range []string{"exFAT", "FAT32", "unknown"} {
		_, err := r.StorageParent(parent)
		wantCode(t, err, errs.Unsupported)
	}
	probeErr = errors.New("volume lookup failed")
	if _, err := r.StorageParent(parent); !errors.Is(err, probeErr) {
		t.Fatalf("expected volume lookup error, got %v", err)
	}
}

func TestStorageDestinationVolumeExisting(t *testing.T) {
	r := newRoot(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, AvdName(1)+".avd")
	writeFile(t, filepath.Join(r.AvdHome(), AvdName(1)+".ini"), []byte("path="+dir))
	writeFile(t, filepath.Join(dir, "config.ini"), []byte("config"))
	original := storageVolumeFileSystem
	t.Cleanup(func() { storageVolumeFileSystem = original })
	storageVolumeFileSystem = func(string) (string, error) { return "NTFS", nil }
	if err := r.RegisterStorage(1, dir); err != nil {
		t.Fatal(err)
	}
	// A previously registered instance must remain available as a migration source.
	storageVolumeFileSystem = func(string) (string, error) { return "exFAT", nil }
	other := filepath.Join(parent, AvdName(2)+".avd")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	wantCode(t, r.RegisterStorage(2, other), errs.Unsupported)
	for _, path := range []string{r.StorageRecord(2), filepath.Join(other, StorageOwner)} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected registration at %s: %v", path, err)
		}
	}
	if got, err := r.ResolveInstanceDir(1); err != nil || got != dir {
		t.Fatalf("existing instance: got %q, %v", got, err)
	}
	if got, err := r.ResolveInstanceDir(2); err != nil || got != r.DefaultInstanceDir(2) {
		t.Fatalf("default location: got %q, %v", got, err)
	}
}
