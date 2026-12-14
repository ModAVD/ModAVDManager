//go:build windows

package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/root"
)

func pkgSum256(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// TestCheckEmulatorNextEngine: a package that carries engine-next must have its
// launcher, qemu and a marker whose hashes match; the classic check is
// unchanged.
func TestCheckEmulatorNextEngine(t *testing.T) {
	r := writeRoot(t, 37, nil)
	emu := filepath.Join(r.Dir, "sdk", "emulator")
	version, _ := ParseVersion("v0.37.0")
	want := root.LegacyEmuBuild(37)
	if err := checkEmulator(emu, want, version); err != nil {
		t.Fatalf("classic package: %v", err)
	}
	dir := filepath.Join(emu, root.NextEngineDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	launcher, qemu := []byte("next launcher"), []byte("next qemu")
	write := func(name string, body []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	marker := func(launcherHash string) {
		t.Helper()
		b, err := json.Marshal(root.EngineMarker{Version: "0.50.1", BaseCommit: "0123456789abcdef",
			SHA256: map[string]string{"emulator.exe": launcherHash, "qemu-system-x86_64.exe": pkgSum256(qemu)}})
		if err != nil {
			t.Fatal(err)
		}
		write(root.EngineMarkerFile, b)
	}
	write("emulator.exe", launcher)
	write("qemu-system-x86_64.exe", qemu)

	if err := checkEmulator(emu, want, version); err == nil || !strings.Contains(err.Error(), root.EngineMarkerFile) {
		t.Fatalf("engine-next without a marker: %v", err)
	}
	marker(pkgSum256(launcher))
	if err := checkEmulator(emu, want, version); err != nil {
		t.Fatalf("marked engine-next: %v", err)
	}
	// A different launcher than the marker records is not our build.
	write("emulator.exe", []byte("next launcher changed"))
	marker(pkgSum256(launcher))
	if err := checkEmulator(emu, want, version); err == nil || !strings.Contains(err.Error(), "自编版") {
		t.Fatalf("changed launcher: %v", err)
	}
}
