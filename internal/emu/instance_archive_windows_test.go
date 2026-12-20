//go:build windows

package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/host"
)

func TestInstanceArchiveRefusesBusySourceBeforeExport(t *testing.T) {
	m, _, i, _, _ := nextCloneSetup(t)
	lock, ok, e := host.TryLock(m.lockPath(i, "start"))
	if e != nil || !ok {
		t.Fatalf("start lock: %v, %v", ok, e)
	}
	defer lock.Unlock()
	dest := filepath.Join(t.TempDir(), "one.modavd")
	if _, e = m.ExportInstance(context.Background(), i, dest, nil); errs.CodeOf(e) != errs.Busy {
		t.Fatalf("busy source: %v", e)
	}
	if _, e = os.Lstat(dest); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("export touched destination while starting")
	}
}
