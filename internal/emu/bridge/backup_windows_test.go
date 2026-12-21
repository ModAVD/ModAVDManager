package bridge

import (
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"os"
	"path/filepath"
	"testing"
)

func TestCaptureRecordsOnlyFixedFilesAndOptionalVendor(t *testing.T) {
	const payload = "0000000000000000000000000000000000000000000000000000000000000000"
	dir := t.TempDir()
	for name, contents := range map[string]string{
		contract.WritableSystemMarker: "", "system.img.qcow2": "original system", "unrelated.txt": "do not copy",
		"config.ini": "hw.cpu.ncore=4",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	space := func(string) (uint64, error) { return 0, nil }
	if _, err := CaptureBackup(t.Context(), dir, payload, space); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("disk headroom: %v", err)
	}
	snap, err := CaptureBackup(t.Context(), dir, payload, func(string) (uint64, error) { return 1 << 40, nil })
	if err != nil || snap.Files["vendor.img.qcow2"] != "absent" || !snap.MissingTransport {
		t.Fatalf("snapshot: %+v %v", snap, err)
	}
	backup := filepath.Join(dir, BackupDir)
	if got, err := fileHash(t.Context(), filepath.Join(backup, "system.img.qcow2")); err != nil || got != snap.Files["system.img.qcow2"] {
		t.Fatalf("copy digest: %s %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(backup, "unrelated.txt")); !os.IsNotExist(err) {
		t.Fatalf("unrelated backup content: %v", err)
	}
	DiscardBackup(dir)
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("discard left backup: %v", err)
	}
}
