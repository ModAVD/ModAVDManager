package ui

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestClassicMigrationHintPersists(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ModAVD")
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			show, err := claimClassicMigrationHint(dir)
			if err != nil {
				t.Errorf("claim: %v", err)
			} else if show {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if n := wins.Load(); n != 1 {
		t.Fatalf("%d requests won the hint claim", n)
	}
	if _, err := os.Stat(filepath.Join(dir, classicMigrationHintFile)); err != nil {
		t.Fatalf("missing durable flag: %v", err)
	}
	// A manager with no in-memory state (a restart, upgrade or another root) uses the same saved file.
	if show, err := claimClassicMigrationHint(dir); show || err != nil {
		t.Fatalf("claim from another manager: show=%v err=%v", show, err)
	}
	if show, err := claimClassicMigrationHint(filepath.Join(dir, classicMigrationHintFile)); show || err == nil {
		t.Fatalf("unwritable settings: show=%v err=%v", show, err)
	}
}
