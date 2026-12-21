package gameimport

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/root"
	"modavd/internal/testutil"
)

func managerTestRoot(t *testing.T, indexes ...int) *root.Root {
	t.Helper()
	dir := testutil.TempDir(t)
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(`{"adbServerPort": 20391, "scriptAdbServerPort": 20392}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range indexes {
		avdDir := filepath.Join(r.AvdHome(), root.AvdName(i)+".avd")
		if err := os.MkdirAll(avdDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.AvdHome(), root.AvdName(i)+".ini"), []byte("path="+avdDir+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(avdDir, "config.ini"), []byte("hw.cpu.ncore=4\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func copyTestExe(t *testing.T, path string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o755); err != nil {
		t.Fatal(err)
	}
}
