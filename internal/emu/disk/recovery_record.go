package disk

import (
	"errors"
	"modavd/internal/host"
	"os"
	"path/filepath"
)

// WriteRecoveryRecord flushes recovery state before any overlay is moved or changed.
func WriteRecoveryRecord(ref, id string) error {
	f, err := os.CreateTemp(filepath.Dir(ref), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.WriteString(id)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	return host.MoveFileReplaceThrough(f.Name(), ref)
}
