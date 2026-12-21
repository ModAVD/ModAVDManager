package diag

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/host"
	"modavd/internal/root"
)

func TestBootTimingRotationAndBound(t *testing.T) {
	if !root.CurrentPlatform().Supported() || !adb.OwnershipSupported {
		t.Skip("emulator lifecycle unavailable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "mas_3-boot-timing.log")
	previous := strings.Repeat("x", bootTimingMax-20)
	if err := os.WriteFile(path, []byte(previous), 0600); err != nil {
		t.Fatal(err)
	}
	trace := &BootTrace{start: time.Now(), request: "test-Run", instance: 3}
	trace.Mark(0, trace.start, "request", "start")
	trace.EnterRound()
	trace.Launched("initial")
	for i := 0; i < bootTimingEvents+30; i++ {
		trace.Event("fixture", "observed")
	}
	trace.Finish(dir, errors.New("sensitive error"))
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := os.ReadFile(path + ".1")
	if err != nil || string(rotated) != previous {
		t.Fatalf("previous timing log not preserved: %v", err)
	}
	if bootTimingEvents != 384 || len(got) > bootTimingMax || strings.Count(string(got), "\n") != bootTimingEvents+1 ||
		!strings.Contains(string(got), "phase=round launched reason=initial") ||
		!strings.Contains(string(got), "phase=request return ok=false truncated=true endpoint=boot-return") || strings.Contains(string(got), "sensitive error") {
		t.Fatalf("wrong bound/terminal/privacy: %d bytes %d lines", len(got), strings.Count(string(got), "\n"))
	}
}

func TestBootTimingUnwritableTargets(t *testing.T) {
	if !root.CurrentPlatform().Supported() || !adb.OwnershipSupported {
		t.Skip("emulator lifecycle unavailable")
	}
	for _, tc := range []string{"busy lock", "current directory", "rotated directory"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			name := "mas_3-boot-timing.log"
			path := filepath.Join(dir, name)
			switch tc {
			case "busy lock":
				lock, ok, err := host.TryLock(filepath.Join(dir, "."+name+".lock"))
				if err != nil || !ok {
					t.Fatalf("fixture lock: %t, %v", ok, err)
				}
				defer lock.Unlock()
			case "current directory":
				if err := os.Mkdir(path, 0755); err != nil {
					t.Fatal(err)
				}
			case "rotated directory":
				if err := os.Mkdir(path+".1", 0755); err != nil {
					t.Fatal(err)
				}
			}
			trace := &BootTrace{start: time.Now(), request: "test-Run", instance: 3}
			trace.Finish(dir, nil)
			if tc == "current directory" {
				if st, err := os.Stat(path); err != nil || !st.IsDir() {
					t.Fatalf("target directory changed: %v", err)
				}
			} else if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("created current trace despite %s: %v", tc, err)
			}
			if tc == "rotated directory" {
				if st, err := os.Stat(path + ".1"); err != nil || !st.IsDir() {
					t.Fatalf("rotated directory changed: %v", err)
				}
			}
		})
	}
}
