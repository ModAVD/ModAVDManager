package macos

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"modavd/internal/posix"
	"modavd/internal/posix/generation"
)

func TestGenerationStoreChecksInstallationVolume(t *testing.T) {
	base := t.TempDir()
	volume, err := VolumeFileSystem(base)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := generation.NewRef(strings.Repeat("a", 64), strings.Repeat("b", 64))
	if err != nil {
		t.Fatal(err)
	}
	trials := 0
	s, err := OpenGenerationStore(base, func(context.Context, generation.Ref) error { return nil }, func(context.Context, generation.Ref, string) error { trials++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(base, "control")); !os.IsNotExist(err) {
		t.Fatal("opening changed the installation", err)
	}
	sel, err := s.Activate(t.Context(), pair, false)
	if volume != "apfs" || requireLocalAPFS(base) != nil {
		if err == nil || trials != 0 {
			t.Fatal("accepted a non-APFS installation", err)
		}
		return
	}
	if err != nil || trials != 1 || sel.Generation.ID != pair.ID {
		t.Fatal("APFS activation", err, trials)
	}
}

// Exercise the existing shared ancestor itself without creating entries in it.
func TestGenerationSyncSystemAncestor(t *testing.T) {
	const path = "/private/tmp"
	if err := requireLocalAPFS(path); err != nil {
		t.Skipf("requires a local APFS temporary directory: %v", err)
	}
	dir, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode()&os.ModeSticky == 0 || info.Mode().Perm() != 0777 || os.Geteuid() == 0 {
		t.Skip("requires a non-root user and a root-owned sticky temporary directory")
	}
	if err := posix.SyncFile(dir); err != nil {
		t.Fatal(err)
	}
}
