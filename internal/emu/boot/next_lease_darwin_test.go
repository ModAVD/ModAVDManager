//go:build darwin && arm64 && cgo

package boot

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestNextLeaseRollbackOnlyBeforeStart(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	const i = 1
	for _, dir := range []string{filepath.Join(r.AvdHome(), root.AvdName(i)+".avd"), r.EngineEmulatorDir(), r.CoreDir()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	l, err := r.NewNextLease(i)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.WriteNextLease(l); err != nil {
		t.Fatal(err)
	}
	assertReserved := func() {
		t.Helper()
		if current, err := r.ReadNextLease(i); err != nil || current != l {
			t.Fatalf("lost original reservation: %+v, %v", current, err)
		}
	}
	unknown := errors.New("lost helper")
	if rollbackUnstarted(r, l, unknown) != unknown {
		t.Fatal("lost ambiguous launch error")
	}
	assertReserved()
	cause := errs.Wrap(errs.LaunchFailed, errs.BeforeStart(os.ErrNotExist), "exec")
	replacement, err := r.NewNextLease(i)
	if err != nil {
		t.Fatal(err)
	}
	rollbackUnstarted(r, replacement, cause)
	assertReserved()
	if err := rollbackUnstarted(r, l, cause); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rollback: %v", err)
	}
	if _, err := r.ReadNextLease(i); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reservation was not removed: %v", err)
	}
}

func TestNextNeverRemovesRunLock(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "hardware-qemu.ini.lock")
	if err := os.WriteFile(lock, []byte("0"), 0600); err != nil {
		t.Fatal(err)
	}
	if nextPortsAndLockFree(dir, 21000) {
		t.Fatal("ignored a leftover lock")
	}
	if data, err := os.ReadFile(lock); err != nil || string(data) != "0" {
		t.Fatal("modified a run lock")
	}
}
