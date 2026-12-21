//go:build windows

package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/emu/instancearchive"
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

func TestInstanceArchiveRestoreMode(t *testing.T) {
	for _, mode := range []string{"", avd.DataEncryptionEncrypted, avd.DataEncryptionNone} {
		s := instancearchive.Settings{DataEncryption: mode, Initialized: true}
		opt := archiveOptions(s)
		meta := archiveMetadata(opt, s.Initialized)
		want := mode
		if want == "" {
			want = avd.DataEncryptionEncrypted
		}
		if got := avd.DataEncryptionMeta(meta); got != want || meta.Has(avd.DataEncryptionKey) != (mode == avd.DataEncryptionNone) {
			t.Fatalf("mode %q restored as %q: %v", mode, got, meta)
		}
	}
}

func TestInstanceArchiveSkipsLeftoverSlots(t *testing.T) {
	r, _ := portPlanRoot(t)
	if err := os.MkdirAll(avd.Dir(r, 0), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(avd.IniPath(r, 1), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if i, err := New(r, nil).nextArchiveIndex(); err != nil || i < 2 {
		t.Fatalf("selected %d with leftovers in slots 0 and 1: %v", i, err)
	}
}
