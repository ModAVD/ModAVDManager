package emu

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

const testDataEncryptionLine = "/dev/block/vdc   /data     ext4      noatime,nosuid,nodev,nomblk_io_submit,errors=panic   wait,check,quota,checkpoint=block,fileencryption=aes-256-xts:aes-256-cts,reservedsize=128M,fsverity,keydirectory=/metadata/vold/metadata_encryption,latemount\n"

func fakeDataEncryptionSource(t *testing.T, body []byte) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), "system.img")
	if err := os.WriteFile(source, body, 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := hashDataEncryptionFile(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	old := dataEncryptionExpectedHash
	dataEncryptionExpectedHash = func() string { return want }
	t.Cleanup(func() { dataEncryptionExpectedHash = old })
	oldFree := dataEncryptionDiskFree
	dataEncryptionDiskFree = func(string) (uint64, error) { return 1 << 40, nil }
	t.Cleanup(func() { dataEncryptionDiskFree = oldFree })
	return source
}

func TestDataEncryptionPatchPinnedPlay37Image(t *testing.T) {
	source := os.Getenv("MODAVD_TEST_PLAY37_IMAGE")
	if source == "" {
		t.Skip("set MODAVD_TEST_PLAY37_IMAGE to a local API 37 Google Play system.img")
	}
	if err := validateDataEncryptionOriginal(context.Background(), source); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "system-img-data-none.img")
	if _, err := patchDataEncryptionImage(context.Background(), source, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := hashDataEncryptionFile(context.Background(), dst); err != nil {
		t.Fatal(err)
	} else if got == dataEncryptionExpectedHash() {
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

func TestDataEncryptionFakeImageGenerationAndReuse(t *testing.T) {
	source := fakeDataEncryptionSource(t, append([]byte("prefix-noise\n"), []byte(testDataEncryptionLine+"suffix-noise\n")...))
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(r.GuestPatchDir(), dataEncryptionLock)) })
	got, err := ensureDataEncryptionImage(context.Background(), r, source)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mustReadFile(t, got)), "checkpoint=block,reservedsize=128M,fsverity,latemount") {
		t.Fatal("patched image retained encryption fstab flags")
	}
	if got2, err := ensureDataEncryptionImage(context.Background(), r, source); err != nil || got2 != got {
		t.Fatalf("reuse failed: path=%q err=%v", got2, err)
	}
}

func TestDataEncryptionRejectsMalformedFakeImagesAndMetadata(t *testing.T) {
	cases := []struct {
		name string
		body []byte
	}{
		{"zero-target", []byte("no target\n")},
		{"two-targets", []byte(testDataEncryptionLine + testDataEncryptionLine)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := fakeDataEncryptionSource(t, tc.body)
			r, err := root.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ensureDataEncryptionImage(context.Background(), r, source); err == nil {
				t.Fatal("malformed image was accepted")
			}
		})
	}
	meta := jsonord.NewObject().Obj()
	meta.Set(avd.DataEncryptionKey, jsonord.NewString("something-else"))
	if _, err := dataEncryptionMode(meta); err == nil {
		t.Fatal("invalid metadata value was accepted")
	}
}

func TestDataEncryptionRejectsSourceHashMismatch(t *testing.T) {
	source := filepath.Join(t.TempDir(), "system.img")
	if err := os.WriteFile(source, []byte(testDataEncryptionLine), 0o644); err != nil {
		t.Fatal(err)
	}
	old := dataEncryptionExpectedHash
	dataEncryptionExpectedHash = func() string { return strings.Repeat("0", 64) }
	t.Cleanup(func() { dataEncryptionExpectedHash = old })
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ensureDataEncryptionImage(context.Background(), r, source); err == nil {
		t.Fatal("source hash mismatch was accepted")
	}
}

func TestDataEncryptionLockWaitHonorsContext(t *testing.T) {
	source := fakeDataEncryptionSource(t, []byte(testDataEncryptionLine))
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.GuestPatchDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	held, ok, err := host.TryLock(filepath.Join(r.GuestPatchDir(), dataEncryptionLock))
	if err != nil || !ok {
		t.Fatalf("lock setup: ok=%v err=%v", ok, err)
	}
	defer held.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := ensureDataEncryptionImage(ctx, r, source); err == nil {
		t.Fatal("lock wait ignored context cancellation")
	}
}

func TestCloneMetaKeepsDataEncryption(t *testing.T) {
	for _, key := range cloneMetaDrop {
		if key == avd.DataEncryptionKey {
			t.Fatalf("clone metadata drops %s", avd.DataEncryptionKey)
		}
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDataEncryptionLauncherArgs(t *testing.T) {
	base := []string{"-avd", "mas_0", "-qemu", "-device", "virtio"}
	if got := dataEncryptionLauncherArgs(append([]string(nil), base...), ""); strings.Contains(strings.Join(got, " "), "-system") {
		t.Fatalf("encrypted launch unexpectedly selected a system image: %q", got)
	}
	got := dataEncryptionLauncherArgs(append([]string(nil), base...), `C:\patch\system-img-data-none.img`)
	if !slices.Contains(got, "-system") || !slices.Contains(got, `C:\patch\system-img-data-none.img`) {
		t.Fatalf("plaintext launch did not select patched image: %q", got)
	}
}
