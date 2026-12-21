//go:build darwin || linux

package posix

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestHostFileIdentityAndLockEvidence(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "runtime")
	alias := filepath.Join(dir, "alias")
	if err := os.WriteFile(source, []byte("guest"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(source, alias); err != nil {
		t.Fatal(err)
	}
	if !SamePath(source, alias) || RootIdentity(source) != RootIdentity(alias) {
		t.Fatal("same inode did not match")
	}
	missing := filepath.Join(dir, "missing")
	if SamePath(missing, missing) || SamePath("", "") {
		t.Fatal("unreadable path was accepted")
	}
	if b, _, err := ReadIdentityFile(source, 5); err != nil || string(b) != "guest" {
		t.Fatalf("read %q: %v", b, err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{alias, dir, missing, fifo} {
		if _, _, err := ReadIdentityFile(path, 5); err == nil {
			t.Fatalf("unsafe identity file %s", filepath.Base(path))
		}
	}
	if _, _, err := ReadIdentityFile(source, 4); err == nil {
		t.Fatal("accepted oversized file")
	}
	hardlink := filepath.Join(dir, "hardlink")
	if err := os.Link(source, hardlink); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadIdentityFile(hardlink, 5); err == nil {
		t.Fatal("accepted hard-linked process evidence")
	}
	// Replacing the name must break its old identity even on a case-insensitive volume.
	old := RootIdentity(source)
	if err := os.Rename(source, filepath.Join(dir, "previous")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("guest"), 0600); err != nil {
		t.Fatal(err)
	}
	if old == RootIdentity(source) {
		t.Fatal("accepted replaced file")
	}
}
