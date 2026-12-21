//go:build darwin || linux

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
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

const sampleART = "system@priv-app@Settings@Settings.apk@classes."

// Synthetic compiler output. The integration test verifies real ext4
// structures and isolation, not that Android can execute these bytes.
func sampleArchive(t *testing.T, names ...string) []byte {
	t.Helper()
	return sampleArchiveWithPAX(t, nil, names...)
}

func sampleArchiveWithPAX(t *testing.T, pax map[string]string, names ...string) []byte {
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
		copy(data[len(data)-32:], "end of "+filepath.Ext(n))
		h := &tar.Header{Name: n, Size: int64(len(data)), Mode: 0777, Uid: 23001, Gid: 23002}
		if pax != nil {
			h.Format = tar.FormatPAX
			h.PAXRecords = pax
			h.ModTime = time.Unix(100, 1234)
		}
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
	if err := g.Audit(t.Context(), k, image); err != nil {
		t.Fatalf("baseline fixture rejected: %v", err)
	}
	reject := func(test string, guest androidGuest, key Key, candidate Image) {
		t.Helper()
		if err := guest.Audit(t.Context(), key, candidate); !errors.Is(err, ErrIsolation) {
			t.Fatalf("%s: got %v, want ErrIsolation", test, err)
		}
	}
	otherABI := k
	otherABI.ABI = "x86_64"
	signed := image
	signed.Proof = g.authenticate(otherABI, signed.Digest)
	reject("other ABI", g, otherABI, signed)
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
	android := func(id byte) Guest {
		g, err := Android(core, [32]byte{id}, run)
		must(t, err)
		return g
	}
	g := android(1)
	ctx := t.Context()
	l, err := c.Acquire(ctx, k, g)
	must(t, err)
	dst := t.TempDir()
	_, err = l.Derive(ctx, dst, 0)
	must(t, err)
	l.Close()
	inspect := func(command string) string {
		cmd := exec.CommandContext(ctx, filepath.Join(dir, "debugfs/debugfs"), "-R", command, filepath.Join(dst, diskName))
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		out, err := cmd.Output()
		must(t, err)
		return string(out)
	}
	if root := inspect("ls -p /"); !strings.Contains(root, "/dalvik-cache/") || strings.Contains(root, "donor") || strings.Contains(root, "/misc/") || strings.Contains(root, "/system/") {
		t.Fatal(root)
	}
	if files := inspect("ls -p /dalvik-cache/arm64"); !strings.Contains(files, sampleART+"dex") || !strings.Contains(files, sampleART+"vdex") {
		t.Fatal(files)
	}
	mode := regexp.MustCompile(`\bType:\s+regular\s+Mode:\s+0644\b`)
	owner := regexp.MustCompile(`\bUser:\s+1000\s+Group:\s+1000\b`)
	expected := tar.NewReader(bytes.NewReader(sampleArchive(t, sampleART+"dex", sampleART+"vdex")))
	for range 2 {
		entry, err := expected.Next()
		must(t, err)
		want, err := io.ReadAll(expected)
		must(t, err)
		path := "/dalvik-cache/arm64/" + entry.Name
		if stat := inspect("stat " + path); !mode.MatchString(stat) || !owner.MatchString(stat) {
			t.Fatalf("%s: unexpected mode or owner: %s", entry.Name, stat)
		}
		got := inspect("cat " + path)
		if !bytes.Equal([]byte(got), want) {
			t.Fatalf("%s: read %d bytes, expected %d matching bytes", entry.Name, len(got), len(want))
		}
		t.Logf("%s: matched %d bytes, mode 0644, uid:gid 1000:1000", entry.Name, len(want))
	}
	l, err = c.Acquire(ctx, k, android(1))
	must(t, err)
	l.Close()
	if runs != 1 {
		t.Fatal("rebooted donor", runs)
	}
	if _, err = c.Acquire(ctx, k, android(2)); !errors.Is(err, ErrIsolation) {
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

func TestToolDrainsVerboseDiagnostics(t *testing.T) {
	var log toolLog
	for range 8 {
		n, err := log.Write(bytes.Repeat([]byte("x"), 4097))
		if n != 4097 || err != nil {
			t.Fatal(n, err)
		}
	}
	if len(log) != 16<<10 {
		t.Fatal("diagnostic size", len(log))
	}
	const child = "baseline-noisy-child"
	if os.Args[len(os.Args)-1] == child {
		_, err := io.WriteString(os.Stderr, strings.Repeat("diagnostic\n", 1<<15))
		must(t, err)
		return
	}
	exe, err := os.Executable()
	must(t, err)
	must(t, runTool(t.Context(), t.TempDir(), exe, 15*time.Second,
		"-test.run=^TestToolDrainsVerboseDiagnostics$", "--", child))
}

func TestToolKeepsFinalDiagnostic(t *testing.T) {
	const child = "baseline-error-child"
	if os.Args[len(os.Args)-1] == child {
		_, err := io.WriteString(os.Stderr, strings.Repeat("diagnostic\n", 1<<15)+"No space left on device\n")
		must(t, err)
		os.Exit(1)
	}
	exe, err := os.Executable()
	must(t, err)
	err = runTool(t.Context(), t.TempDir(), exe, 15*time.Second,
		"-test.run=^TestToolKeepsFinalDiagnostic$", "--", child)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("lost final diagnostic: %v", err)
	}
}

func TestToolTimeoutKeepsContextError(t *testing.T) {
	const child = "baseline-tool-timeout-child"
	if os.Args[len(os.Args)-1] == child {
		time.Sleep(10 * time.Second)
		return
	}
	exe, err := os.Executable()
	must(t, err)
	err = runTool(t.Context(), t.TempDir(), exe, 100*time.Millisecond, "-test.run=^TestToolTimeoutKeepsContextError$", "--", child)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrTemplate) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runTool(ctx, t.TempDir(), exe, time.Minute, "-test.run=^$"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAndroidBindingReportsSpecificErrors(t *testing.T) {
	dir := t.TempDir()
	core := filepath.Join(dir, "core")
	secret := [32]byte{1}
	run := func(context.Context, Key, string, io.Writer) error { return nil }
	must(t, os.MkdirAll(filepath.Dir(filepath.Join(core, Formatter)), 0700))
	if _, err := Android(core, [32]byte{}, run); !errors.Is(err, syscall.EINVAL) {
		t.Fatal(err)
	}
	if _, err := Android(core, secret, nil); !errors.Is(err, syscall.EINVAL) {
		t.Fatal(err)
	}
	if _, err := Android(core, secret, run); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, name := range []string{Formatter, Checker} {
		must(t, os.WriteFile(filepath.Join(core, name), nil, 0700))
	}
	alias := filepath.Join(t.TempDir(), "alias")
	must(t, os.Symlink(dir, alias))
	if _, err := Android(filepath.Join(alias, "core"), secret, run); err != nil {
		t.Fatal("parent alias", err)
	}
	leaf := filepath.Join(dir, "linked-core")
	must(t, os.Symlink(core, leaf))
	if _, err := Android(leaf, secret, run); !errors.Is(err, ErrIsolation) {
		t.Fatal("linked core", err)
	}
	must(t, os.Remove(filepath.Join(core, Checker)))
	must(t, os.Symlink(filepath.Join(core, Formatter), filepath.Join(core, Checker)))
	if _, err := Android(core, secret, run); !errors.Is(err, ErrIsolation) {
		t.Fatal("linked tool", err)
	}
}

func TestProjectionAllowsOnlyBenignPAX(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		ok         bool
	}{
		{"comment", "timestamped build", true},
		{"SCHILY.xattr.security.selinux", "untrusted", false},
		{"SCHILY.xattr.user.secret", "private", false},
		{"vendor.unknown", "x", false},
	} {
		input := sampleArchiveWithPAX(t, map[string]string{tc.key: tc.value}, sampleART+"dex", sampleART+"vdex")
		var out bytes.Buffer
		err := projectART(t.Context(), bytes.NewReader(input), &out)
		if tc.ok {
			must(t, err)
			if bytes.Contains(out.Bytes(), []byte(tc.value)) {
				t.Fatal("copied guest metadata")
			}
		} else if !errors.Is(err, ErrIsolation) {
			t.Fatal(tc.key, err)
		}
	}
}
