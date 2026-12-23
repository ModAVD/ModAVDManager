//go:build darwin || linux

package posix

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLockFileRejectsReplacedOrLinkedInode(t *testing.T) {
	for _, replace := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "lock")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if replace {
			if err := os.Rename(path, path+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Link(path, path+".alias"); err != nil {
			t.Fatal(err)
		}
		if err := LockFile(t.Context(), f, syscall.LOCK_EX, false); !errors.Is(err, syscall.ESTALE) {
			t.Fatal(err)
		}
	}
}

func TestLockFileModesAndDeadline(t *testing.T) {
	open := func(path string) *os.File {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		info, err := f.Stat()
		if err != nil || !OwnedFile(info) {
			t.Fatal(err)
		}
		return f
	}
	path := filepath.Join(t.TempDir(), "lock")
	a, b, c := open(path), open(path), open(path)
	for _, f := range []*os.File{a, b} {
		if err := LockFile(t.Context(), f, syscall.LOCK_SH, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := LockFile(t.Context(), c, syscall.LOCK_EX, false); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := LockFile(ctx, c, syscall.LOCK_EX, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if err := errors.Join(a.Close(), b.Close()); err != nil {
		t.Fatal(err)
	}
	if err := LockFile(t.Context(), c, syscall.LOCK_EX, true); err != nil {
		t.Fatal(err)
	}
}
