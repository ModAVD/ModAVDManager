package generation

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/macos"
)

func TestGenerationStoreChecksInstallationVolume(t *testing.T) {
	base := t.TempDir()
	volume, err := macos.VolumeFileSystem(base)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := NewRef(strings.Repeat("a", 64), strings.Repeat("b", 64))
	if err != nil {
		t.Fatal(err)
	}
	trials := 0
	s, err := OpenMacOSStore(base, func(context.Context, Ref) error { return nil }, func(context.Context, Ref, string) error { trials++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(base, "control")); !os.IsNotExist(err) {
		t.Fatal("opening changed the installation", err)
	}
	sel, err := s.Activate(t.Context(), pair, false)
	if volume != "apfs" || macos.RequireLocalAPFS(base) != nil {
		if err == nil || trials != 0 {
			t.Fatal("accepted a non-APFS installation", err)
		}
		return
	}
	if err != nil || trials != 1 || sel.Generation.ID != pair.ID {
		t.Fatal("APFS activation", err, trials)
	}
}
