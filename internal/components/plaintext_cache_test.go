package components

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/host"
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
	if err := invalidatePlaintextSystemImageCache(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("cache file remains: %s (%v)", path, err)
		}
	}
}

func TestInvalidatePlaintextSystemImageCacheWaitsForGenerationLock(t *testing.T) {
	if !root.CurrentPlatform().Windows() {
		t.Skip("plaintext cache is Windows-only")
	}
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.GuestPatchDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(r.GuestPatchDir(), ".system-img-data-encryption.lock")
	held, ok, err := host.TryLock(path)
	if err != nil || !ok {
		t.Fatalf("lock setup: ok=%v err=%v", ok, err)
	}
	done := make(chan error, 1)
	go func() { done <- invalidatePlaintextSystemImageCache(t.Context(), r) }()
	select {
	case err := <-done:
		t.Fatalf("invalidation did not wait for generation lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	held.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("invalidation stayed blocked after generation lock release")
	}
}
