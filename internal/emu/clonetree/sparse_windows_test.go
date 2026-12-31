package clonetree

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"modavd/internal/errs"
	"modavd/internal/win"
)

func TestSparseSourceMustFlush(t *testing.T) {
	for _, mode := range []string{"readonly", "denied", "normal-readonly", "symlink"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "source.img")
			dst := filepath.Join(dir, "copy.img")
			f, err := os.Create(src)
			if err != nil {
				t.Fatal(err)
			}
			if mode != "normal-readonly" {
				var n uint32
				if err := windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil); err != nil {
					f.Close()
					t.Fatal(err)
				}
			}
			if _, err := f.WriteAt([]byte("tail"), (8<<20)-4); err != nil {
				f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			if mode == "symlink" {
				link := filepath.Join(dir, "link.img")
				if err := os.Symlink(src, link); err != nil {
					if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
						t.Skip(err)
					}
					t.Fatal(err)
				}
				src = link
			} else if mode == "denied" {
				r, err := win.OpenStableRead(src)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
			} else {
				if err := os.Chmod(src, 0444); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(src, 0600)
			}
			handled, err := CopySparse(t.Context(), src, dst, 8<<20, make([]byte, 64<<10), func(int64) {})
			if mode == "symlink" {
				if err != nil || !handled {
					t.Fatalf("sparse link target fell back to a full copy: handled=%v err=%v", handled, err)
				}
				data, err := os.ReadFile(dst)
				if err != nil || len(data) != 8<<20 || string(data[len(data)-4:]) != "tail" {
					t.Fatalf("missing tail: bytes=%d err=%v", len(data), err)
				}
				return
			}
			if mode == "normal-readonly" {
				if handled || err != nil {
					t.Fatalf("plain file: %v %v", handled, err)
				}
			} else if errs.CodeOf(err) != errs.Internal {
				t.Fatalf("copy accepted an unflushable sparse source or returned an unexpected error: handled=%v err=%v", handled, err)
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Fatalf("unexpected output %v", err)
			}
		})
	}
}
