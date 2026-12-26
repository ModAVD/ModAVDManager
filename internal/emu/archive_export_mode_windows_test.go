//go:build windows

package emu

import (
	"errors"
	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveExportRejectsUnknownEncryptionLikeStartup(t *testing.T) {
	m, _, i, _, _ := nextCloneSetup(t)
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(avd.DataEncryptionKey, jsonord.NewString("unknown-fixture"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "unknown.modavd")
	_, err := m.ExportInstance(t.Context(), i, dest, nil)
	if errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(errs.OutputOf(err), avd.DataEncryptionKey) {
		t.Fatalf("failed to reject unknown encryption metadata: %v", err)
	}
	if _, err = os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive was created: %v", err)
	}
}
