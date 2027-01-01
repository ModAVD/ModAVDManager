//go:build linux || darwin

package clonetree

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSparseRangesAndCancellation(t *testing.T) {
	const length = 8 << 20
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, off := range []int64{777, 5<<20 + 77} {
		if _, err = f.WriteAt([]byte("data"), off); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.Truncate(length); err != nil {
		t.Fatal(err)
	}
	if err = f.Sync(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1024)
	var copied int64
	handled, err := CopySparse(t.Context(), src, dst, length, buf, func(n int64) { copied += n })
	if err != nil {
		t.Fatal(err)
	}
	if !handled {
		t.Skip("filesystem does not expose sparse ranges")
	}
	if copied <= 0 || copied >= length || Occupied(dst, length) >= length {
		t.Fatalf("lost holes: %d bytes written", copied)
	}
	want, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("sparse copy differs", err)
	}
	stop := filepath.Join(dir, "stopped")
	if _, err := CopySparse(t.Context(), src, stop, length+1, buf, func(int64) {}); err == nil {
		t.Fatal("accepted a truncated source")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	handled, err = CopySparse(ctx, src, stop, length, buf, func(int64) { cancel() })
	if !handled || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %t %v", handled, err)
	}
	if _, err := os.Stat(stop); !os.IsNotExist(err) {
		t.Fatal("partial copy left behind", err)
	}
}

func TestPrivateExtentCopy(t *testing.T) {
	srcDir, dstDir := t.TempDir(), t.TempDir()
	src, dst := filepath.Join(srcDir, "userdata.img"), filepath.Join(dstDir, "userdata.img")
	original := bytes.Repeat([]byte("private"), 30000)
	if err := os.WriteFile(src, original, 0600); err != nil {
		t.Fatal(err)
	}
	ok, err := cloneExtents(src, dst, int64(len(original)))
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			t.Fatal("unavailable clone left a file", err)
		}
		t.Log("testing the fallback on a volume without file cloning")
		c := Copier{SparseCopy: CopySparse, KeepsHoles: KeepsHoles(), DiskFree: func(string) (uint64, error) { return 1 << 30, nil }}
		if err = c.CopyBase(t.Context(), src, dst); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Log("testing the native file clone")
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatal("different destination", err)
	}
	if _, err = cloneExtents(src, dst, int64(len(original))); err == nil {
		t.Fatal("destination overwritten")
	}
	if err = os.WriteFile(dst, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(src)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatal("source changed through destination", err)
	}
}
