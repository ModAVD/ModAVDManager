package emu

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBootTimingRotationAndBound(t *testing.T) {
	if err := requireLifecycle(); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "mas_3-boot-timing.log")
	previous := strings.Repeat("x", bootTimingMax-20)
	if err := os.WriteFile(path, []byte(previous), 0600); err != nil {
		t.Fatal(err)
	}
	trace := &bootTrace{start: time.Now(), request: "test-run", instance: 3}
	trace.mark(0, trace.start, "request", "start")
	trace.enterRound()
	for i := 0; i < bootTimingEvents+30; i++ {
		trace.event("fixture", "observed")
	}
	trace.finish(dir, errors.New("sensitive error"))
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := os.ReadFile(path + ".1")
	if err != nil || string(rotated) != previous {
		t.Fatalf("previous timing log not preserved: %v", err)
	}
	if len(got) > bootTimingMax || strings.Count(string(got), "\n") != bootTimingEvents+1 ||
		!strings.Contains(string(got), "phase=request return ok=false truncated=true") || strings.Contains(string(got), "sensitive error") {
		t.Fatalf("wrong bound/terminal/privacy: %d bytes %d lines", len(got), strings.Count(string(got), "\n"))
	}
}
