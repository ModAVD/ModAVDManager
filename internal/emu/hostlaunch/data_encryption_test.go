package hostlaunch

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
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
	oldPlatform := dataEncryptionPlatformWindows
	dataEncryptionPlatformWindows = func() bool { return true }
	t.Cleanup(func() { dataEncryptionPlatformWindows = oldPlatform })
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

func TestPatchDataEncryptionLineRejectsMalformedUnseparatedFlags(t *testing.T) {
	line := []byte("/dev/block/vdc   /data ext4 wait,check fileencryption=aes-256-xts:aes-256-cts keydirectory=/metadata/vold/metadata_encryption")
	if _, matched, err := patchDataEncryptionLine(line); err == nil || matched {
		t.Fatalf("malformed flags were accepted: matched=%v err=%v", matched, err)
	}
}

func TestDataEncryptionCopyAcrossBlocks(t *testing.T) {
	// Short binary fragments, a CRLF target across a block boundary,
	// then a long run without a newline and a partial final block.
	prefix := bytes.Repeat([]byte{0, 0xff, 0, '\n'}, (1<<18)-1)
	line := strings.TrimSuffix(testDataEncryptionLine, "\n")
	body := append(bytes.Clone(prefix), line+"\r\n"...)
	body = append(body, make([]byte, (1<<20)+13)...)
	source := fakeDataEncryptionSource(t, body)
	dst := filepath.Join(t.TempDir(), "patched.img")
	got, err := patchDataEncryptionImage(t.Context(), source, dst)
	if err != nil {
		t.Fatal(err)
	}
	patched, _, err := patchDataEncryptionLine([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	copy(body[len(prefix):], patched)
	if !bytes.Equal(mustReadFile(t, dst), body) || got.PatchedLineOffset != int64(len(prefix)) ||
		got.PatchedLineLength != int64(len(line)+2) {
		t.Fatal("copy changed bytes or offsets outside the target")
	}
	sum, err := hashDataEncryptionFile(t.Context(), dst)
	if err != nil || sum != got.ImageSHA256 || got.SourceSHA256 != dataEncryptionExpectedHash() {
		t.Fatalf("incorrect image digests: %+v, readback %s, %v", got, sum, err)
	}
}

func TestDataEncryptionFakeImageGenerationAndReuse(t *testing.T) {
	source := fakeDataEncryptionSource(t, append([]byte("prefix-noise\n"), []byte(testDataEncryptionLine+"suffix-noise\n")...))
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(r.GuestPatchDir()) })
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
	var sidecar dataEncryptionImageMeta
	if err := json.Unmarshal(mustReadFile(t, filepath.Join(r.GuestPatchDir(), dataEncryptionNoneMeta)), &sidecar); err != nil {
		t.Fatal(err)
	}
	if sidecar.PatchedLineOffset != int64(len("prefix-noise\n")) || sidecar.PatchedLineLength != int64(len(testDataEncryptionLine)) {
		t.Fatalf("bad patched line location: offset=%d length=%d", sidecar.PatchedLineOffset, sidecar.PatchedLineLength)
	}
	line := make([]byte, sidecar.PatchedLineLength)
	f, err := os.Open(got)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.ReadAt(line, sidecar.PatchedLineOffset)
	_ = f.Close()
	if err != nil || strings.Contains(string(line), dataEncryptionFileFlag) || strings.Contains(string(line), dataEncryptionKeyFlag) {
		t.Fatalf("sidecar location does not identify the patched line: err=%v line=%q", err, line)
	}
	// An old sidecar without offsets must be treated as stale and regenerated.
	legacy := sidecar
	legacy.PatchedLineOffset, legacy.PatchedLineLength = 0, 0
	legacyBytes, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(r.GuestPatchDir(), dataEncryptionNoneMeta), legacyBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureDataEncryptionImage(context.Background(), r, source); err != nil {
		t.Fatalf("legacy sidecar was not regenerated: %v", err)
	}
	var regenerated dataEncryptionImageMeta
	if err := json.Unmarshal(mustReadFile(t, filepath.Join(r.GuestPatchDir(), dataEncryptionNoneMeta)), &regenerated); err != nil {
		t.Fatal(err)
	}
	if regenerated.PatchedLineLength != int64(len(testDataEncryptionLine)) {
		t.Fatalf("regenerated sidecar still lacks offset/length: %+v", regenerated)
	}
}

func dataEncryptionSystemImageFixture(t *testing.T, mode string, body []byte) (*SystemImages, *avd.Instance, string) {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const imageDir = "system-images/android-37.0/google_apis_playstore/x86_64"
	source := filepath.Join(r.RuntimeSDK(), imageDir, "system.img")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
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
	oldPlatform := dataEncryptionPlatformWindows
	dataEncryptionPlatformWindows = func() bool { return true }
	t.Cleanup(func() { dataEncryptionPlatformWindows = oldPlatform })
	meta := jsonord.NewObject().Obj()
	if mode != "" {
		meta.Set(avd.DataEncryptionKey, jsonord.NewString(mode))
	}
	raw := []byte(`{"instances":{"3":{"dataEncryption":"` + mode + `"}}}`)
	if mode == "" {
		raw = []byte(`{"instances":{"3":{}}}`)
	}
	if err := os.WriteFile(r.MetadataPath(), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := avd.NewIni()
	cfg.Set("image.sysdir.1", imageDir)
	cfg.Set("abi.type", "x86_64")
	cfg.Set("hw.cpu.arch", "x86_64")
	in := &avd.Instance{Index: 3, Name: "mas_3", Config: cfg, Engine: engine.Next}
	return &SystemImages{Root: r, Log: logx.Nop()}, in, source
}

func TestDataEncryptionSystemImageGuardAndLauncherSelection(t *testing.T) {
	body := append([]byte("prefix-noise\n"), []byte(testDataEncryptionLine+"suffix-noise\n")...)
	t.Run("none-generates-patched-system", func(t *testing.T) {
		m, in, _ := dataEncryptionSystemImageFixture(t, avd.DataEncryptionNone, body)
		args, err := m.ApplyDataEncryptionSystemImage(context.Background(), in, []string{"-avd", "mas_3"})
		if err != nil || args == nil {
			t.Fatalf("none did not generate patched image: args=%v err=%v", args, err)
		}
		if !slices.Contains(args, "-system") || len(args) < 2 || !strings.Contains(args[len(args)-1], dataEncryptionNoneImage) {
			t.Fatalf("none launch omitted -system: %q", args)
		}
	})
	t.Run("source-hash-mismatch-refuses-without-launch-args", func(t *testing.T) {
		m, in, _ := dataEncryptionSystemImageFixture(t, avd.DataEncryptionNone, body)
		dataEncryptionExpectedHash = func() string { return strings.Repeat("0", 64) }
		if args, err := m.ApplyDataEncryptionSystemImage(context.Background(), in, []string{"-avd", "mas_3"}); err == nil || args != nil {
			t.Fatalf("hash mismatch was accepted: args=%v err=%v", args, err)
		}
	})
	t.Run("bad-target-refuses", func(t *testing.T) {
		m, in, source := dataEncryptionSystemImageFixture(t, avd.DataEncryptionNone, []byte("no target\n"))
		if args, err := m.ApplyDataEncryptionSystemImage(context.Background(), in, []string{"-avd", "mas_3"}); err == nil || args != nil {
			t.Fatalf("bad target was accepted: source=%s args=%v err=%v", source, args, err)
		}
	})
	t.Run("missing-key-keeps-encrypted-stock-image", func(t *testing.T) {
		m, in, _ := dataEncryptionSystemImageFixture(t, "", body)
		args, err := m.ApplyDataEncryptionSystemImage(context.Background(), in, []string{"-avd", "mas_3"})
		if err != nil || args == nil {
			t.Fatalf("missing key selected patched image: args=%v err=%v", args, err)
		}
		if slices.Contains(args, "-system") {
			t.Fatalf("encrypted launch selected -system: %q", args)
		}
	})
	t.Run("invalid-value-refuses", func(t *testing.T) {
		m, in, _ := dataEncryptionSystemImageFixture(t, "something-else", body)
		if args, err := m.ApplyDataEncryptionSystemImage(context.Background(), in, []string{"-avd", "mas_3"}); err == nil || args != nil {
			t.Fatalf("invalid metadata was accepted: args=%v err=%v", args, err)
		}
	})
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
	if _, err := DataEncryptionMode(meta); err == nil {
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

func TestDataEncryptionRejectsLowDiskBeforeGeneration(t *testing.T) {
	source := fakeDataEncryptionSource(t, []byte(testDataEncryptionLine))
	oldFree := dataEncryptionDiskFree
	dataEncryptionDiskFree = func(string) (uint64, error) { return 0, nil }
	t.Cleanup(func() { dataEncryptionDiskFree = oldFree })
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ensureDataEncryptionImage(context.Background(), r, source); err == nil {
		t.Fatal("low free space was accepted")
	}
	if _, err := os.Stat(filepath.Join(r.GuestPatchDir(), dataEncryptionNoneImage)); !os.IsNotExist(err) {
		t.Fatalf("low-space check left a destination image: %v", err)
	}
}

func TestDataEncryptionCleansStaleGenerationTemps(t *testing.T) {
	source := fakeDataEncryptionSource(t, []byte(testDataEncryptionLine))
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stale := []string{
		filepath.Join(r.GuestPatchDir(), ".system-img-data-none-stale"),
		filepath.Join(r.GuestPatchDir(), ".system-img-data-none-meta-stale"),
	}
	if err := os.MkdirAll(r.GuestPatchDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range stale {
		if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ensureDataEncryptionImage(context.Background(), r, source); err != nil {
		t.Fatal(err)
	}
	for _, path := range stale {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("stale generation temp remains: %s (%v)", path, err)
		}
	}
}

func TestDataEncryptionConcurrentEnsureWaitsAndReuses(t *testing.T) {
	source := fakeDataEncryptionSource(t, []byte(testDataEncryptionLine))
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(r.GuestPatchDir(), dataEncryptionLock)
	held, ok, err := host.TryLock(lockPath)
	if err != nil || !ok {
		t.Fatalf("lock setup: ok=%v err=%v", ok, err)
	}
	results := make(chan struct {
		path string
		err  error
	}, 2)
	for range 2 {
		go func() {
			path, err := ensureDataEncryptionImage(context.Background(), r, source)
			results <- struct {
				path string
				err  error
			}{path, err}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	held.Unlock()
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.path == "" || first.path != second.path {
		t.Fatalf("concurrent ensure failed: first=%+v second=%+v", first, second)
	}
}

func TestDataEncryptionGenerationLogsProgress(t *testing.T) {
	m, in, _ := dataEncryptionSystemImageFixture(t, avd.DataEncryptionNone, []byte(testDataEncryptionLine))
	var messages []string
	m.Log = logx.New(func(_ logx.Level, message string) { messages = append(messages, message) })
	if _, err := m.dataEncryptionSystemImage(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range messages {
		if strings.Contains(message, "正在准备不加密的 system.img 副本") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("generation progress log missing: %v", messages)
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
