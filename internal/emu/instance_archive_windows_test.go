//go:build windows

package emu

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/emu/disk"
	"modavd/internal/emu/instancearchive"
	"modavd/internal/emu/provision"
	"modavd/internal/errs"
	"modavd/internal/host"
)

func TestInstanceArchiveRefusesBusySourceBeforeExport(t *testing.T) {
	m, _, i, _, _ := nextCloneSetup(t)
	dest := filepath.Join(t.TempDir(), "one.modavd")
	for _, kind := range []string{"disk", "start"} {
		lock, ok, err := host.TryLock(m.lockPath(i, kind))
		if err != nil || !ok {
			t.Fatalf("%s lock: %v, %v", kind, ok, err)
		}
		_, err = m.ExportInstance(t.Context(), i, dest, nil)
		lock.Unlock()
		d := errs.DetailsOf(err)
		if errs.CodeOf(err) != errs.Busy || d[errs.Reason] != "locked" || d[errs.Lock] != kind ||
			!strings.Contains(err.Error(), "无法导出") {
			t.Fatalf("busy source (%s): %v, %v", kind, err, d)
		}
		if _, err = os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("export touched destination while busy")
		}
	}
}

func TestInstanceArchiveRefusesPendingDiskRecovery(t *testing.T) {
	m, _, i, dir, _ := nextCloneSetup(t)
	files := []string{"userdata.img", "userdata.img.qcow2", "encryptionkey.img.qcow2", "userdata.cmp", "userdata.cmp.keep"}
	for _, name := range files {
		writeTestFile(t, filepath.Join(dir, name), name)
	}
	dest := filepath.Join(t.TempDir(), "one.modavd")
	_, err := m.ExportInstance(t.Context(), i, dest, nil)
	if errs.CodeOf(err) != errs.Busy || errs.DetailsOf(err)[errs.Reason] != disk.CompactImageChanged {
		t.Fatalf("export with pending disk recovery: %v", err)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected export destination: %v", err)
	}
	for _, name := range files {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != name {
			t.Errorf("source %s after refused export: %q, %v", name, data, err)
		}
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
		if got := avd.SoundModeMeta(meta); got != avd.DefaultSound {
			t.Fatalf("restored with sound %q", got)
		}
	}
}

func TestInstanceArchiveDefaultTitle(t *testing.T) {
	m, _ := opsTestManager(t)
	for i, title := range []string{"Alpha", "Alpha (6)", "", "mas_1", "emu-7"} {
		writeTestFile(t, avd.IniPath(m.Root, i), "")
		writeTestFile(t, avd.ConfigPath(m.Root, i), "avd.ini.displayname="+title+"\n")
	}
	for _, tc := range []struct {
		saved string
		dst   int
		want  string
	}{
		{"Other", 6, "Other"},
		{"mas_1", 6, "mas_1 (6)"},
		{"Alpha", 6, "Alpha (7)"},
		{"mas_2", 6, ""},
		{"emu-2", 6, "emu-2 (6)"},
		{"", 7, "emu-7 (7)"},
	} {
		if got, err := m.defaultArchiveTitle(tc.saved, tc.dst); err != nil || got != tc.want {
			t.Errorf("saved %q: got %q, %v, want %q", tc.saved, got, err, tc.want)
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

func TestDeleteInterruptedArchiveBySlot(t *testing.T) {
	const child = "MODAVD_TEST_INTERRUPTED_ARCHIVE_TARGET"
	if dst := os.Getenv(child); dst != "" {
		err := instancearchive.Install(t.Context(), dst, func(stage string) error {
			for _, n := range []string{"userdata.img", "merge.raw"} {
				if err := os.WriteFile(filepath.Join(stage, n), []byte("synthetic"), 0600); err != nil {
					return err
				}
			}
			os.Exit(37) // stop before registration and before deferred cleanup
			return nil
		}, func() error { return errors.New("unexpected registration") })
		t.Fatalf("child did not simulate interruption: %v", err)
	}
	m, _ := opsTestManager(t)
	if err := os.MkdirAll(m.Root.AvdHome(), 0700); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 1} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDeleteInterruptedArchiveBySlot$")
		cmd.Env = append(os.Environ(), child+"="+avd.Dir(m.Root, i))
		out, err := cmd.CombinedOutput()
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 37 {
			t.Fatalf("interruption failed: %v %s", err, out)
		}
	}
	other := filepath.Join(m.Root.AvdHome(), ".modavd-import-unowned")
	if err := os.WriteFile(other, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if left := provision.Leftovers(m.Root, 0); len(left) == 0 {
		t.Fatal("interrupted slot is invisible to delete")
	}
	lock, err := m.creationAttempt().Begin(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Delete(t.Context(), 0)
	lock.Unlock()
	if errs.CodeOf(err) != errs.Busy {
		t.Fatalf("active owner's stage accepted for deletion: %v", err)
	}
	if _, err := m.Delete(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	if left := provision.Leftovers(m.Root, 0); len(left) != 0 {
		t.Fatalf("slot 0 not cleared: %v", left)
	}
	if left := provision.Leftovers(m.Root, 1); len(left) == 0 {
		t.Fatal("deleted the other interrupted import")
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != "keep" {
		t.Fatalf("changed unrelated file: %v", err)
	}
}

func TestArchiveImportSkipsUnmarkedStagingName(t *testing.T) {
	m, _ := opsTestManager(t)
	first, err := m.nextArchiveIndex()
	if err != nil {
		t.Fatal(err)
	}
	// An interrupted Install can leave this directory after Mkdir but before the owner marker.
	stage := filepath.Join(m.Root.AvdHome(), ".modavd-import-"+filepath.Base(avd.Dir(m.Root, first)))
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := m.FreeIndex(); err != nil || got != first {
		t.Fatalf("ordinary create should still be able to use slot %d; got %d, %v", first, got, err)
	}
	if _, err := m.Delete(t.Context(), first); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("explicit delete must not claim an unmarked directory: %v", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		next, err := m.nextArchiveIndex()
		if err != nil || next == first {
			t.Fatalf("import %d reused occupied staging name of slot %d: next=%d, err=%v", attempt+1, first, next, err)
		}
		if err := instancearchive.Install(t.Context(), avd.Dir(m.Root, next), func(string) error { return nil }, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(stage)
	if err != nil || len(entries) != 0 {
		t.Fatalf("unowned stage should remain empty and intact: entries=%v, err=%v", entries, err)
	}
}

func TestArchiveImportSkipsBatchReservationWithoutCreatingLocks(t *testing.T) {
	m, _ := opsTestManager(t)
	indexes, err := m.FreeIndexes(2)
	if err != nil {
		t.Fatal(err)
	}
	reservations, err := m.ReserveCreateIndexes(t.Context(), indexes)
	if err != nil {
		t.Fatal(err)
	}
	for _, reservation := range reservations {
		defer reservation.Release()
	}
	other := New(m.Root, nil)
	next, err := other.nextArchiveIndex()
	if err != nil || next == indexes[0] || next == indexes[1] {
		t.Fatalf("import selected a queued slot: %d (%v), reserved %v", next, err, indexes)
	}
	if _, err = os.Lstat(m.lockPath(next, "create")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("only looking for an import slot materialized its create lock: %v", err)
	}
	if !m.creationAttempt().Held(indexes[0]) || !m.creationAttempt().Held(indexes[1]) {
		t.Fatal("import lookup released the batch reservation")
	}
}
