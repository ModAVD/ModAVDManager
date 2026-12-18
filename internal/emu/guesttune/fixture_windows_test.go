package guesttune

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/root"
	"modavd/internal/testutil"
)

// Tests exercise temporary metadata directly; no emulator or real instance is opened.
func guestTuneTestRoot(t *testing.T) *root.Root {
	t.Helper()
	dir := testutil.TempDir(t)
	if base := os.Getenv("MODAVD_TEST_TMP"); base != "" {
		base = filepath.Join(base, "emu-guesttune")
		if err := os.MkdirAll(base, 0o755); err != nil {
			t.Fatal(err)
		}
		dir = testutil.MkdirTemp(t, base, "t-")
	}
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(`{"adbServerPort": 20391, "scriptAdbServerPort": 20392}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
