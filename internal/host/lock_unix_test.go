//go:build (darwin && cgo) || (linux && amd64)

package host

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestFileLockAcrossProcesses(t *testing.T) {
	const childKey = "MODAVD_TEST_BUSY_LOCK"
	if path := os.Getenv(childKey); path != "" {
		if held, err := ExclusiveLockHeld(path); err != nil || !held {
			t.Fatal("child did not see parent lock", held, err)
		}
		if l, ok, err := Lock(path, 20*time.Millisecond); err != nil || ok || l != nil {
			t.Fatal("expected timeout", ok, err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "avd", ".mas_0.start.lock")
	if held, err := ExclusiveLockHeld(path); held || err != nil {
		t.Fatal(held, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("probe created directory", err)
	}
	l, ok, err := TryLock(path)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer l.Unlock()
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if other, ok, err := TryLock(path); other != nil || ok || err != nil {
		t.Fatal("second handle must conflict", ok, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFileLockAcrossProcesses$")
	cmd.Env = append(os.Environ(), childKey+"="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	l.Unlock()
	if held, err := ExclusiveLockHeld(path); err != nil || held {
		t.Fatal("lock not released", held, err)
	}
	again, ok, err := TryLock(path)
	if err != nil || !ok {
		t.Fatal("lock not reusable", ok, err)
	}
	defer again.Unlock()
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Fatal("lock file replaced", err)
	}
}

func TestLockRejectsNonRegularFile(t *testing.T) {
	dir := t.TempDir()
	link, fifo := filepath.Join(dir, "link"), filepath.Join(dir, "fifo")
	if err := os.Symlink(filepath.Join(dir, "target"), link); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, fifo, dir} {
		if held, err := ExclusiveLockHeld(path); err == nil || held {
			t.Fatalf("invalid probe %q: %t, %v", path, held, err)
		}
		if lock, ok, err := TryLock(path); err == nil || ok || lock != nil {
			t.Fatalf("invalid lock %q: %t, %v", path, ok, err)
		}
	}
}
