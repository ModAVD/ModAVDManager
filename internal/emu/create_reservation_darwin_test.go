//go:build darwin && arm64

package emu

import (
	"os"
	"testing"

	"modavd/internal/adb"
	"modavd/internal/emu/provision"
	"modavd/internal/host"
)

// Delete releases its create lock before removeLockFiles: the next queued
// create can already own that file. On Darwin it must survive cleanup with
// the same inode, so an independent caller cannot lock a replacement file.
func TestDarwinCleanupPreservesCreateReservation(t *testing.T) {
	if !adb.OwnershipSupported {
		t.Skip("native Darwin lifecycle requires cgo")
	}
	m := bootTestManager(t)
	const i = 3
	reservations, err := m.ReserveCreateIndexes(t.Context(), []int{i})
	if err != nil {
		t.Fatal(err)
	}
	defer reservations[0].Release()
	path := m.lockPath(i, "create")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Only the create lock changes; ordinary auxiliary cleanup remains.
	watch := m.lockPath(i, "watch")
	if err := os.WriteFile(watch, nil, 0600); err != nil {
		t.Fatal(err)
	}
	m.removeLockFiles(i)
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("cleanup removed or replaced the reserved create lock: %v", err)
	}
	if _, err := os.Stat(watch); !os.IsNotExist(err) {
		t.Fatalf("unrelated watch-lock cleanup changed: %v", err)
	}
	if lock, ok, err := host.TryLock(path); err != nil || ok {
		if ok {
			lock.Unlock()
		}
		t.Fatalf("another handle acquired the reserved slot after cleanup: ok=%v err=%v", ok, err)
	}
	if left := provision.Leftovers(m.Root, i); len(left) != 0 {
		t.Fatalf("lock file incorrectly classified as incomplete instance: %v", left)
	}
	if files := provision.FilesOnDisk(m.Root, i); len(files) != 0 {
		t.Fatalf("lock file incorrectly occupied instance slot: %v", files)
	}
	reservations[0].Release()
	lock, ok, err := host.TryLock(path)
	if err != nil || !ok {
		t.Fatalf("released fixed create lock cannot be reused: ok=%v err=%v", ok, err)
	}
	defer lock.Unlock()
	reused, err := os.Stat(path)
	if err != nil || !os.SameFile(before, reused) {
		t.Fatalf("released lock was not reused: %v", err)
	}
}
