package clonetree

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/win"
)

// Exercise the streaming path even on Windows hosts with native sparse
// ranges, including a run spanning adjacent pages and a partial last page.
func TestCopyNonzeroPages(t *testing.T) {
	const page = 4096
	for _, tc := range []struct {
		name    string
		offsets []int
		budget  int64
		written int64
		refuse  bool
	}{
		{"empty", nil, 0, 0, false},
		{"middle", []int{page + 1}, page, page, false},
		{"cross-page", []int{page - 1, page}, 2 * page, 2 * page, false},
		{"cross-buffer", []int{3*page - 1, 3 * page, 6*page + 2}, 2*page + 3, 2*page + 3, false},
		{"over-budget", []int{0, 4 * page}, page, page, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			data := make([]byte, 6*page+3)
			for _, off := range tc.offsets {
				data[off] = 0x7b
			}
			src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
			if err := os.WriteFile(src, data, 0600); err != nil {
				t.Fatal(err)
			}
			in, err := os.Open(src)
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			out, err := os.Create(dst)
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			var wrote int64
			size := int64(len(data))
			err = copyNonzeroPages(t.Context(), in, out, size, tc.budget, make([]byte, 3*page+7), func(n int64) { wrote += n })
			if wrote != tc.written || tc.refuse != (err != nil) {
				t.Fatalf("wrote %d bytes, err=%v", wrote, err)
			}
			if tc.refuse {
				if st, e := out.Stat(); errs.CodeOf(err) != errs.PrecheckFailed || e != nil || st.Size() > tc.budget {
					t.Fatalf("wrote past the budget: %v %v %v", st, e, err)
				}
				return
			}
			if err := out.Truncate(size); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("copy differs: %v", err)
			}
		})
	}
}

func TestSparseCopyPartialTail(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	path, copyPath := filepath.Join(src, "disk.img"), filepath.Join(dst, "disk.img")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var n uint32
	if err := windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil); err != nil {
		t.Fatal(err)
	}
	const logical = (1 << 20) + 1
	if _, err := f.Write(make([]byte, 4096)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{42}, logical-1); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	c := Copier{KeepsHoles: true, SparseCopy: CopySparse}
	files, need, err := c.Plan(t.Context(), src, engine.Spec{}, "")
	if err != nil || need >= logical {
		t.Fatalf("plan: need=%d err=%v", need, err)
	}
	var last contract.Progress
	written, err := c.Copy(t.Context(), 1, src, dst, files, need, func(p contract.Progress) { last = p })
	if err != nil || written < 1 || written > need || last.Done != 1000 || last.Total != 1000 {
		t.Fatalf("written=%d need=%d progress=%+v err=%v", written, need, last, err)
	}
	got, err := os.ReadFile(copyPath)
	if err != nil || len(got) != logical || got[logical-1] != 42 || !bytes.Equal(got[:logical-1], make([]byte, logical-1)) {
		t.Fatalf("wrong copy: length=%d err=%v", len(got), err)
	}
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	handled, err := CopySparse(t.Context(), path, copyPath, logical, make([]byte, 4096), func(int64) {
		if _, err := f.WriteAt([]byte{43}, logical); err != nil {
			t.Fatal(err)
		}
	})
	if !handled || errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("source grew during copy: handled=%t err=%v", handled, err)
	}
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Fatalf("partial copy left behind: %v", err)
	}
}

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
			if mode == "normal-readonly" {
				// A lone write at EOF can create a hole even without
				// FSCTL_SET_SPARSE. Make the plain-file control dense.
				if _, err := f.Write(make([]byte, 8<<20)); err != nil {
					f.Close()
					t.Fatal(err)
				}
			} else {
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
