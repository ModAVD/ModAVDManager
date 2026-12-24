//go:build windows

package win

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestExclusiveLockProbeDoesNotCreateFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "avd")
	path := filepath.Join(dir, ".mas_1.create.lock")
	if held, err := ExclusiveLockHeld(path); err != nil || held {
		t.Fatalf("probe absent lock: held=%t, err=%v", held, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("probe created lock directory: %v", err)
	}
	l, ok, err := TryLock(path)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer l.Unlock()
	if held, err := ExclusiveLockHeld(path); err != nil || !held {
		t.Fatalf("probe held lock: held=%t, err=%v", held, err)
	}
	l.Unlock()
	if held, err := ExclusiveLockHeld(path); err != nil || held {
		t.Fatalf("probe released lock: held=%t, err=%v", held, err)
	}
}
