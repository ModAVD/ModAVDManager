package bridge

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/errs"
)

func TestRestoreRejectsIncompleteBackupBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "system.img.qcow2")
	if err := os.WriteFile(src, []byte("must remain intact"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreBackup(context.Background(), 3, dir, false, nil, nil); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("restore admitted incomplete backup: %v", err)
	}
	if b, err := os.ReadFile(src); err != nil || string(b) != "must remain intact" {
		t.Fatalf("overlay changed: %q %v", b, err)
	}
}
