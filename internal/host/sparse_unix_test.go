//go:build linux || (darwin && arm64 && cgo)

package host

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestSparseFile(t *testing.T) {
	const size = 32 << 20
	sparse, full := filepath.Join(t.TempDir(), "sparse"), filepath.Join(t.TempDir(), "full")
	if err := os.WriteFile(sparse, []byte("head"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(sparse, size); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(full)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(bytes.Repeat([]byte("full"), 1<<20/4)); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil { // blocks may be given out only when the data is written back
		t.Fatal(err)
	}
	for path, want := range map[string]bool{sparse: true, full: false} {
		if got, err := IsSparseFile(path); err != nil || got != want {
			n, _ := AllocatedFileBytes(path)
			t.Errorf("%s: sparse = %v (%v), %d bytes on disk", filepath.Base(path), got, err, n)
		}
	}
	if _, err := IsSparseFile(sparse + ".missing"); !os.IsNotExist(err) {
		t.Errorf("missing file: %v", err)
	}
}
