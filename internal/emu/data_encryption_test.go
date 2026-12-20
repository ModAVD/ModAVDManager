package emu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDataEncryptionPatchPinnedPlay37Image(t *testing.T) {
	source := os.Getenv("MODAVD_TEST_PLAY37_IMAGE")
	if source == "" {
		t.Skip("set MODAVD_TEST_PLAY37_IMAGE to a local API 37 Google Play system.img")
	}
	if err := validateDataEncryptionOriginal(context.Background(), source); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "system-img-data-none.img")
	if err := patchDataEncryptionImage(context.Background(), source, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := hashDataEncryptionFile(context.Background(), dst); err != nil {
		t.Fatal(err)
	} else if got == dataEncryptionOriginalSHA256 {
		t.Fatal("patched image retained the original hash")
	}
}

func TestPatchDataEncryptionLineKeepsLengthAndRemovesOnlyFlags(t *testing.T) {
	line := []byte("/dev/block/vdc   /data     ext4      noatime,nosuid,nodev,nomblk_io_submit,errors=panic   wait,check,quota,checkpoint=block,fileencryption=aes-256-xts:aes-256-cts,reservedsize=128M,fsverity,keydirectory=/metadata/vold/metadata_encryption,latemount")
	got, matched, err := patchDataEncryptionLine(line)
	if err != nil || !matched {
		t.Fatalf("patchDataEncryptionLine: matched=%v err=%v", matched, err)
	}
	if len(got) != len(line) {
		t.Fatalf("line length changed: got %d want %d", len(got), len(line))
	}
	if strings.Contains(string(got), dataEncryptionFileFlag) || strings.Contains(string(got), dataEncryptionKeyFlag) {
		t.Fatalf("encryption flags remain: %q", got)
	}
	if !strings.Contains(string(got), "wait,check,quota,checkpoint=block,reservedsize=128M,fsverity,latemount") {
		t.Fatalf("unexpected replacement: %q", got)
	}
}

func TestPatchDataEncryptionLineRejectsAlreadyPlaintextTarget(t *testing.T) {
	line := []byte("/dev/block/vdc   /data ext4 wait,check,quota,checkpoint=block,reservedsize=128M,fsverity,latemount")
	if _, matched, err := patchDataEncryptionLine(line); err == nil || matched {
		t.Fatalf("expected a target line without encryption flags to be rejected: matched=%v err=%v", matched, err)
	}
}
