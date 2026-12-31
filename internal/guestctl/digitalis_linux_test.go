//go:build linux

package guestctl

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClearDigitalisStarting(t *testing.T) {
	module := filepath.Join(t.TempDir(), "module")
	marker := filepath.Join(module, DigitalisStarting)
	clear := func(step, id string, want bool) {
		t.Helper()
		if got, err := clearDigitalisStarting(module, id); err != nil || got != want {
			t.Fatalf("%s: %v %v", step, got, err)
		}
	}
	start := func() {
		t.Helper()
		if err := os.Mkdir(marker, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	there := func() bool { _, err := os.Lstat(marker); return err == nil }

	clear("no module", "a", false)
	if _, err := os.Stat(module); err == nil {
		t.Fatal("made the module's folder")
	}
	if err := os.Mkdir(module, 0o755); err != nil {
		t.Fatal(err)
	}
	clear("first launch", "a", false)
	// Digitalis brings Android down, and the guest starts again by itself: same command line, the marker stays.
	start()
	clear("restarted by itself", "a", false)
	if !there() {
		t.Fatal("cleared the marker of the same launch")
	}
	clear("next launch", "b", true)
	if there() {
		t.Fatal("the marker is still there")
	}
	start()
	clear("the one after", "c", true)
	if names, _ := os.ReadDir(module); len(names) != 1 {
		t.Errorf("left behind: %v", names)
	}
	// Anything else than the empty folder the hook makes is not ours.
	start()
	if err := os.WriteFile(filepath.Join(marker, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := clearDigitalisStarting(module, "d"); err == nil || got || !there() {
		t.Error("removed a folder with something in it")
	}
}
