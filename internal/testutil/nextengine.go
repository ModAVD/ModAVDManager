package testutil

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// NextEngineLayout is a fake new engine directory laid out like the real
// package (ref\next-engine-listing.txt): the launcher and source.properties at
// the top, qemu under bin\.
type NextEngineLayout struct {
	Dir          string
	LauncherPath string
	CheckPath    string
	QemuPath     string
	LauncherHash string
	QemuHash     string
}

// WriteNextEngine creates dir as a new engine directory. launcher is the
// launcher's file name and qemuRel is qemu's path relative to dir,
// "/"-separated. It returns the paths and SHA-256 hashes of the programs, for a
// marker the caller writes itself (the marker's type lives in root, which
// root's own tests cannot import through this package).
func WriteNextEngine(t testing.TB, dir, launcher, qemuRel string) NextEngineLayout {
	t.Helper()
	launcherBody := []byte("new engine launcher")
	checkBody := []byte("new engine check")
	qemuBody := []byte("new engine qemu")
	launcherPath := filepath.Join(dir, launcher)
	checkPath := filepath.Join(dir, "emulator-check.exe")
	qemuPath := filepath.Join(dir, filepath.FromSlash(qemuRel))
	if err := os.MkdirAll(filepath.Dir(qemuPath), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path string, body []byte) {
		t.Helper()
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(launcherPath, launcherBody)
	write(checkPath, checkBody)
	write(qemuPath, qemuBody)
	write(filepath.Join(dir, "source.properties"), []byte("Pkg.Revision=37.9.9\n"))
	sum := func(b []byte) string {
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:])
	}
	return NextEngineLayout{
		Dir:          dir,
		LauncherPath: launcherPath,
		CheckPath:    checkPath,
		QemuPath:     qemuPath,
		LauncherHash: sum(launcherBody),
		QemuHash:     sum(qemuBody),
	}
}
