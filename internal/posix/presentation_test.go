//go:build darwin || linux

package posix

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestGamePresentationIsPerLaunch(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	first, err := HoldGameWindow()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	second, err := HoldGameWindow()
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
	if first.Path() == second.Path() || !filepath.IsAbs(first.Path()) {
		t.Fatal("shared or relative gate")
	}

	// Match the core's read-only, nonblocking shared probe.
	probe := func(path string) *os.File {
		t.Helper()
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() != 0 {
			t.Fatalf("gate metadata: %v, %v", st, err)
		}
		return f
	}
	path := first.Path()
	a, b := probe(path), probe(second.Path())
	held := func(f *os.File) bool {
		t.Helper()
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		if err != nil && !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatal(err)
		}
		return err != nil
	}
	if !held(a) || !held(b) {
		t.Fatal("game revealed before guest readiness")
	}
	first.Release()
	first.Release()
	if held(a) || !held(b) {
		t.Fatal("release did not follow the launch")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("leftover gate: %v", err)
	}
}
