package components

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/root"
)

func TestInvalidatePlaintextSystemImageCache(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.GuestPatchDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	paths := []string{
		filepath.Join(r.GuestPatchDir(), "system-img-data-none.img"),
		filepath.Join(r.GuestPatchDir(), "system-img-data-none.json"),
		filepath.Join(r.GuestPatchDir(), ".system-img-data-none-stale"),
	}
	for _, path := range paths {
		if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := invalidatePlaintextSystemImageCache(r); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("cache file remains: %s (%v)", path, err)
		}
	}
}
