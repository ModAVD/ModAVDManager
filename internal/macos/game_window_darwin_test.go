//go:build darwin && arm64 && cgo

package macos

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestActivateGameWindowRejectsStaleIdentity(t *testing.T) {
	p, ok := FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("missing test process")
	}
	p.Created++
	if ActivateGameWindow(Process{}) || ActivateGameWindow(p) {
		t.Fatal("activated without a matching process")
	}
}

func TestActivateGameWindowFromWorker(t *testing.T) {
	// Explicit opt-in because the test window can briefly take focus.
	if os.Getenv("MODAVD_TEST_GAME_WINDOW") != "1" {
		t.Skip("set MODAVD_TEST_GAME_WINDOW=1 to exercise a native AppKit window")
	}
	probe := filepath.Join(t.TempDir(), "window-probe")
	build := exec.CommandContext(t.Context(), "/usr/bin/cc", "-fobjc-arc", "-framework", "AppKit",
		"testdata/game_window.m", "-o", probe)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building window probe: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", "run", "testdata/game_worker.go", probe).CombinedOutput()
	if err != nil {
		t.Fatalf("AppKit activation probe: %v (%v)\n%s", err, ctx.Err(), out)
	}
	t.Logf("%s", out)
}
