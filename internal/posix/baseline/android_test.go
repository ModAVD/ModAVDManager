//go:build (darwin && arm64 && cgo) || (linux && amd64)

package baseline

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const sampleART = "system@priv-app@Settings@Settings.apk@classes."

// Synthetic compiler output. The integration test verifies real ext4
// structures and isolation, not that Android can execute these bytes.
func sampleArchive(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, n := range names {
		data := make([]byte, 4096)
		copy(data, "vdex")
		if strings.HasSuffix(n, ".dex") {
			copy(data, "\x7fELF\x02\x01")
			data[16] = 3
			data[18] = 183
		}
		h := &tar.Header{Name: n, Size: int64(len(data)), Mode: 0777, Uid: 23001, Gid: 23002}
		must(t, w.WriteHeader(h))
		_, err := w.Write(data)
		must(t, err)
	}
	must(t, w.Close())
	return b.Bytes()
}

func TestAndroidARTProjection(t *testing.T) {
	a, b := sampleART+"dex", sampleART+"vdex"
	for _, names := range [][]string{nil, {a}, {b}, {a, b, a}, {a, b, "system/users/0/settings_secure.xml"},
		{a, b, "misc/adb/adb_keys"}, {a, b, "../" + a}, {a, b, "data@app@Package@Package.apk@classes.dex"},
		{a, b, "system@priv-app@Other@SystemUI.apk@classes.vdex"}} {
		if err := projectART(t.Context(), bytes.NewReader(sampleArchive(t, names...)), io.Discard); !errors.Is(err, ErrIsolation) {
			t.Fatal(names, err)
		}
	}
	data := sampleArchive(t, a, b)
	data[512] = 0
	if err := projectART(t.Context(), bytes.NewReader(data), io.Discard); !errors.Is(err, ErrIsolation) {
		t.Fatal(err)
	}
	var clean bytes.Buffer
	must(t, projectART(t.Context(), bytes.NewReader(sampleArchive(t, a, b)), &clean))
	r := tar.NewReader(&clean)
	for _, name := range []string{"dalvik-cache/", "dalvik-cache/arm64/", "dalvik-cache/arm64/" + a, "dalvik-cache/arm64/" + b} {
		h, err := r.Next()
		must(t, err)
		if h.Name != name || h.Typeflag == tar.TypeReg && (h.Mode != 0644 || h.Uid != 1000 || h.Gid != 1000) {
			t.Fatal(h)
		}
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatal(err)
	}
}

// Keep proof binding and superblock checks in the default suite. The
// optional formatter test below covers an actual image and its file tree.
func TestAndroidProofAndHeader(t *testing.T) {
	_, k, _ := setup(t)
	k.DataGB = 1
	g := androidGuest{key: [32]byte{1}}
	header := make([]byte, 2048)
	sb := header[1024:]
	binary.LittleEndian.PutUint32(sb[4:], 1<<30/4096)
	binary.LittleEndian.PutUint32(sb[24:], 2)
	binary.LittleEndian.PutUint16(sb[56:], 0xef53)
	binary.LittleEndian.PutUint16(sb[58:], 1)
	image := Image{ReaderAt: bytes.NewReader(header), Size: 1 << 30, Digest: strings.Repeat("a", 64)}
	image.Proof = g.authenticate(k, image.Digest)
	if report, err := g.Audit(t.Context(), k, image); err != nil || !report.verified() {
		t.Fatalf("baseline fixture rejected: %+v, %v", report, err)
	}
	reject := func(test string, guest androidGuest, key Key, candidate Image) {
		t.Helper()
		if _, err := guest.Audit(t.Context(), key, candidate); !errors.Is(err, ErrIsolation) {
			t.Fatalf("%s: got %v, want ErrIsolation", test, err)
		}
	}
	reject("other workspace", androidGuest{key: [32]byte{2}}, k, image)
	changed := k
	changed.System = strings.Repeat("c", 64)
	reject("other system image", g, changed, image)
	disk := image
	disk.Digest = strings.Repeat("d", 64)
	reject("changed disk", g, k, disk)
	sb[104] = 1
	reject("filesystem UUID", g, k, image)
	sb[104], sb[96] = 0, 4
	reject("pending journal recovery", g, k, image)
}

func TestAndroidExt4(t *testing.T) {
	dir := os.Getenv("MODAVD_TEST_E2FSPROGS")
	if dir == "" {
		t.Skip("requires an explicit temporary e2fsprogs build")
	}
	c, k, _ := setup(t)
	k.DataGB = 1
	core, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	for src, name := range map[string]string{"misc/mke2fs": Formatter, "e2fsck/e2fsck": Checker} {
		raw, err := os.ReadFile(filepath.Join(dir, src))
		must(t, err)
		must(t, os.MkdirAll(filepath.Join(core, filepath.Dir(name)), 0700))
		must(t, os.WriteFile(filepath.Join(core, name), raw, 0700))
	}
	runs := 0
	run := func(ctx context.Context, k Key, stage string, w io.Writer) error {
		runs++
		must(t, os.WriteFile(filepath.Join(stage, "donor-identity"), []byte("not exported"), 0600))
		_, err := w.Write(sampleArchive(t, sampleART+"dex", sampleART+"vdex"))
		return err
	}
	g := Android(core, [32]byte{1}, run)
	if g == nil {
		t.Fatal("missing formatter")
	}
	ctx := t.Context()
	l, err := c.Acquire(ctx, k, g)
	must(t, err)
	dst := t.TempDir()
	_, err = l.Derive(ctx, dst, 0)
	must(t, err)
	l.Close()
	inspect := func(command string) string {
		out, err := exec.CommandContext(ctx, filepath.Join(dir, "debugfs/debugfs"), "-R", command, filepath.Join(dst, diskName)).Output()
		must(t, err)
		return string(out)
	}
	if root := inspect("ls -p /"); !strings.Contains(root, "/dalvik-cache/") || strings.Contains(root, "donor") || strings.Contains(root, "/misc/") || strings.Contains(root, "/system/") {
		t.Fatal(root)
	}
	if files := inspect("ls -p /dalvik-cache/arm64"); !strings.Contains(files, sampleART+"dex") || !strings.Contains(files, sampleART+"vdex") {
		t.Fatal(files)
	}
	l, err = c.Acquire(ctx, k, Android(core, [32]byte{1}, run))
	must(t, err)
	l.Close()
	if runs != 1 {
		t.Fatal("rebooted donor", runs)
	}
	if _, err = c.Acquire(ctx, k, Android(core, [32]byte{2}, run)); !errors.Is(err, ErrIsolation) {
		t.Fatal("accepted foreign cache", err)
	}
	// The workspace owner can change both disk and JSON. They still cannot
	// turn unaudited bytes into an accepted system template.
	cache := filepath.Join(c.dir, k.ID())
	disk := filepath.Join(cache, diskName)
	meta := filepath.Join(cache, receiptName)
	seal, err := readReceipt(cache)
	must(t, err)
	must(t, os.Chmod(disk, 0600))
	f, err := os.OpenFile(disk, os.O_RDWR, 0)
	must(t, err)
	_, err = f.WriteAt([]byte("unapproved"), seal.Bytes-512)
	must(t, err)
	seal.Digest, err = fingerprint(ctx, f, seal.Bytes)
	must(t, err)
	must(t, f.Close())
	must(t, os.Chmod(disk, 0400))
	raw, err := json.Marshal(seal)
	must(t, err)
	must(t, os.Chmod(meta, 0600))
	must(t, os.WriteFile(meta, raw, 0600))
	must(t, os.Chmod(meta, 0400))
	if _, err = c.Acquire(ctx, k, g); !errors.Is(err, ErrIsolation) {
		t.Fatal("accepted changed disk", err)
	}
}
