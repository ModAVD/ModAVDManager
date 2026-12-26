package instancearchive

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testWrite(t *testing.T, p string, b []byte) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, b, 0600); e != nil {
		t.Fatal(e)
	}
}
func testPin(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func testCodec(t *testing.T, b []byte) Codec {
	t.Helper()
	k := filepath.Join(t.TempDir(), "images", "encryptionkey.img")
	testWrite(t, k, b)
	return Codec{KeyBase: k, KeyPin: testPin(b), ImageID: "synthetic-image"}
}
func testMember(t *testing.T, z *zip.Writer, name string, b []byte) {
	t.Helper()
	w, e := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = w.Write(b); e != nil {
		t.Fatal(e)
	}
}
func testZIP(t *testing.T, dir string, m Manifest, names []string) string {
	t.Helper()
	p := filepath.Join(dir, "restore.modavd")
	f, e := os.Create(p)
	if e != nil {
		t.Fatal(e)
	}
	z := zip.NewWriter(f)
	b, e := json.Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	testMember(t, z, "instance.json", b)
	for _, v := range names {
		var data []byte
		if strings.Count(v, "/") < 2 {
			data = []byte("foo")
		}
		testMember(t, z, v, data)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestArchiveDataEncryptionVersion(t *testing.T) {
	key := []byte("synthetic backing")
	c := testCodec(t, key)
	for _, tc := range []struct {
		version int
		mode    string
		valid   bool
	}{
		{1, "", true}, {1, "encrypted", true}, {2, "none", true},
		{1, "none", false}, {2, "", false}, {2, "encrypted", false},
		{2, "other", false}, {1, "other", false}, {0, "other", false}, {3, "none", false},
	} {
		m := Manifest{Version: tc.version, Image: c.ImageID, Settings: Settings{DataEncryption: tc.mode}, Sizes: [3]int64{12, 16, int64(len(key))}}
		r, err := c.Open(testZIP(t, t.TempDir(), m, nil))
		if err == nil {
			r.Close()
		}
		if (err == nil) != tc.valid {
			t.Errorf("version %d mode %q: %v", tc.version, tc.mode, err)
		}
	}
}

func TestArchiveMemberContract(t *testing.T) {
	key := []byte("synthetic backing")
	c := testCodec(t, key)
	m := Manifest{Version: 1, Image: c.ImageID, Sizes: [3]int64{12, 16, int64(len(key))}}
	p := testZIP(t, t.TempDir(), m, []string{
		"base/0000000000000002", "data/0000000000000003/0000000000000001", "data/0000000000000005",
	})
	r, e := c.Open(p)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if r.Bytes != 6 {
		t.Fatal(r.Bytes)
	}
	dir := t.TempDir()
	original := filepath.Join(dir, "base.img")
	buf := make([]byte, 256)
	if e = r.extract(t.Context(), 0, original, buf, nil, backing{}); e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(original)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	path := filepath.Join(dir, "merged.img")
	if e = r.extract(t.Context(), 1, path, buf, nil, backing{f, r.payloadRanges(0)}); e != nil {
		t.Fatal(e)
	}
	out, e := os.ReadFile(path)
	want := append([]byte{0, 0, 'f', 0, 'o', 'f', 'o', 'o'}, make([]byte, 8)...)
	if e != nil || !bytes.Equal(out, want) {
		t.Fatalf("restored %x; %v", out, e)
	}
	for _, names := range [][]string{
		{"photo.jpg"}, {"data/000000000000000f"}, {"data/0000000000000004", "data/0000000000000005"},
		{"base/0000000000000002/0000000000000001"},
		{"data/0000000000000002/0000000000000000"},
		{"data/0000000000000010/0000000000000001"},
		{"data/000000000000000d/0000000000000004"},
		{"data/0000000000000002/0000000000000003", "data/0000000000000004"},
	} {
		p = testZIP(t, t.TempDir(), m, names)
		if r, e = c.Open(p); e == nil {
			r.Close()
			t.Fatalf("accepted invalid archive %v", names)
		}
	}
	m.Image = "different-sdk"
	if a, e := c.Open(testZIP(t, t.TempDir(), m, nil)); e == nil {
		a.Close()
		t.Fatal("image mismatch was accepted")
	}
}
func TestPublishDoesNotReplace(t *testing.T) {
	dir := t.TempDir()
	s, d := filepath.Join(dir, "temp"), filepath.Join(dir, "backup.modavd")
	testWrite(t, d, []byte("first"))
	testWrite(t, s, []byte("second"))
	if publishNew(s, d) == nil {
		t.Fatal("replaced existing backup")
	}
	b, _ := os.ReadFile(d)
	if string(b) != "first" {
		t.Fatal(string(b))
	}
}
func TestPortableRoundTripWithQemu(t *testing.T) {
	t.Run("encrypted", func(t *testing.T) { testPortableRoundTrip(t, "encrypted", 1) })
	t.Run("none", func(t *testing.T) { testPortableRoundTrip(t, "none", 2) })
}

func testPortableRoundTrip(t *testing.T, mode string, version int) {
	img := os.Getenv("MODAVD_TEST_QEMU_IMG")
	if img == "" {
		var e error
		img, e = exec.LookPath("qemu-img")
		if e != nil {
			t.Skip("qemu-img not installed")
		}
	}
	qio := filepath.Join(filepath.Dir(img), "qemu-io"+filepath.Ext(img))
	if _, e := os.Stat(qio); e != nil {
		t.Skip("qemu-io not installed")
	}
	tctx := t.Context()
	run := func(exe string, args ...string) []byte {
		t.Helper()
		b, e := exec.CommandContext(tctx, exe, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("%s %v: %v: %s", filepath.Base(exe), args, e, b)
		}
		return b
	}
	converted := 0
	tool := func(ctx context.Context, _ time.Duration, a ...string) ([]byte, []byte, int, error) {
		if a[0] == "convert" && a[1] == "-n" {
			converted++
		}
		// Model QEMU's Windows raw-file backend: holes are reported as data.
		if len(a) == 5 && a[0] == "map" && a[2] == "raw" {
			st, e := os.Stat(a[4])
			if e != nil {
				return nil, nil, 0, e
			}
			b, e := json.Marshal([]map[string]interface{}{{"start": 0, "length": st.Size(), "depth": 0, "offset": 0, "data": true, "zero": false}})
			return b, nil, 0, e
		}
		b, e := exec.CommandContext(ctx, img, a...).CombinedOutput()
		if e != nil {
			if er, ok := e.(*exec.ExitError); ok {
				return nil, b, er.ExitCode(), nil
			}
			return nil, nil, 0, e
		}
		return b, nil, 0, nil
	}
	dir := t.TempDir()
	srcroot := filepath.Join(dir, "installation one")
	src := filepath.Join(srcroot, "avd", "mas_1.avd")
	base := filepath.Join(src, "userdata.img")
	srcKey := filepath.Join(srcroot, "sdk", "stock", "encryptionkey.img")
	key := make([]byte, 1<<20)
	copy(key, "ordinary synthetic test bytes")
	testWrite(t, srcKey, key)
	testWrite(t, base, bytes.Repeat([]byte("a"), 4096))
	// Keep the source sparse on Windows as well as on Unix.
	f, e := os.OpenFile(base, os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	if e = makeSparse(f); e != nil {
		f.Close()
		t.Fatal(e)
	}
	if e = f.Truncate(64 << 20); e != nil {
		f.Close()
		t.Fatal(e)
	}
	// This nonzero range is inherited unchanged. It must be in the archive once,
	// while the first nonzero sector (overridden by the overlay below) stays zero.
	if _, e = f.WriteAt(bytes.Repeat([]byte("b"), 3<<20), 40<<20); e != nil {
		f.Close()
		t.Fatal(e)
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	raw := []string{base, srcKey}
	layers := []string{base + ".qcow2", filepath.Join(src, "encryptionkey.img.qcow2")}
	expected := []string{filepath.Join(dir, "expect-data"), filepath.Join(dir, "expect-key")}
	for n, layer := range layers {
		run(img, "create", "-f", "qcow2", "-F", "raw", "-b", raw[n], layer)
		run(qio, "-f", "qcow2", "-c", "write -z 0 4k", "-c", "write -P 0x5a 128k 64k", layer)
		run(img, "convert", "-f", "qcow2", "-O", "raw", layer, expected[n])
	}
	// Exercise both map paths: the private source raw reference is absolute, while the data
	// overlay also contains compressed clusters with no directly readable byte range.
	compressed := base + ".compressed.qcow2"
	run(img, "convert", "-c", "-f", "qcow2", "-O", "qcow2", "-F", "raw", "-B", base, layers[0], compressed)
	if e := os.Remove(layers[0]); e != nil {
		t.Fatal(e)
	}
	if e := os.Rename(compressed, layers[0]); e != nil {
		t.Fatal(e)
	}
	run(img, "compare", "-f", "raw", "-F", "qcow2", expected[0], layers[0])
	testWrite(t, filepath.Join(src, "host-only.txt"), []byte("unrelated private fixture"))
	c := Codec{Tool: tool, KeyBase: srcKey, KeyPin: testPin(key), ImageID: "synthetic-image"}
	bak := filepath.Join(dir, "one.modavd")
	s := Settings{DataEncryption: mode, Title: "Archive Example", MemoryMB: 4096, CPU: 4, FPS: 173, Resolution: 720}
	// The space gate includes materializing a compressed layer, not just the ZIP payload.
	c.DiskFree = func(p string) (uint64, error) {
		if p != dir {
			t.Fatalf("wrong export volume: %s", p)
		}
		return spaceReserve + (8 << 20), nil
	}
	if e := c.Write(tctx, src, bak, s, nil); !errors.Is(e, errExportSpace) || converted != 0 {
		t.Fatalf("low-space export started writing: %v, conversions %d", e, converted)
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, ".modavd-*")); len(entries) != 0 {
		t.Fatalf("low-space export left %v", entries)
	}
	c.DiskFree = nil
	ctx, cancel := context.WithCancel(tctx)
	if e := c.Write(ctx, src, bak, s, func(int64, int64) { cancel() }); !errors.Is(e, context.Canceled) {
		t.Fatalf("cancel: %v", e)
	}
	cancel()
	if _, e := os.Stat(bak); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("canceled export was published")
	}
	matches, _ := filepath.Glob(filepath.Join(dir, ".modavd-*"))
	if len(matches) != 0 {
		t.Fatalf("canceled export left %v", matches)
	}
	if e := c.Write(tctx, src, bak, s, nil); e != nil {
		t.Fatal(e)
	}
	if converted == 0 {
		t.Fatal("compressed source did not exercise the sparse scratch path")
	}
	b, e := os.ReadFile(bak)
	if e != nil || len(b) > 6<<20 || bytes.Contains(b, []byte("unrelated private fixture")) || bytes.Contains(b, []byte(srcroot)) {
		t.Fatalf("unexpected archive length, path or unrelated data: %d, %v", len(b), e)
	}
	t.Logf("Windows-style coarse raw mapping: %d archive bytes for a %d-byte virtual data disk", len(b), 64<<20)
	if e := c.Write(tctx, src, bak, s, nil); !errors.Is(e, os.ErrExist) {
		t.Fatalf("existing archive: %v", e)
	}
	if e := os.Rename(srcroot, filepath.Join(dir, "offline source")); e != nil {
		t.Fatal(e)
	}
	dstroot := filepath.Join(dir, "other installation")
	dst := filepath.Join(dstroot, "avd", "mas_7.avd")
	if e = os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
		t.Fatal(e)
	}
	c.KeyBase = filepath.Join(dstroot, "sdk", "stock", "encryptionkey.img")
	testWrite(t, c.KeyBase, key)
	r, e := c.Open(bak)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if r.Manifest.Version != version || r.Manifest.Settings != s {
		t.Fatal(r.Manifest)
	}
	c.DiskFree = func(p string) (uint64, error) {
		if p != filepath.Dir(dst) {
			t.Fatalf("wrong import volume: %s", p)
		}
		return spaceReserve + r.restoreBytes() - 1, nil
	}
	if e = Install(tctx, dst, func(stage string) error { return c.Restore(tctx, r, stage, nil, nil) }, func() error {
		t.Fatal("low-space import tried to publish")
		return nil
	}); !errors.Is(e, errImportSpace) {
		t.Fatalf("low-space import: %v", e)
	}
	if entries, _ := os.ReadDir(filepath.Dir(dst)); len(entries) != 0 {
		t.Fatalf("low-space import left %v", entries)
	}
	c.DiskFree = nil
	if e = Install(tctx, dst, func(stage string) error { return c.Restore(tctx, r, stage, nil, nil) }, func() error { _, err := os.Stat(filepath.Join(dst, "userdata.img.qcow2")); return err }); e != nil {
		t.Fatal(e)
	}
	if entries, _ := filepath.Glob(filepath.Join(filepath.Dir(dst), ".modavd-*")); len(entries) != 0 {
		t.Fatalf("restore left a scratch directory: %v", entries)
	}
	if entries, _ := os.ReadDir(dst); len(entries) != 3 {
		t.Fatalf("raw scratch disk was published inside the AVD: %v", entries)
	}
	for n, p := range []string{filepath.Join(dst, "userdata.img.qcow2"), filepath.Join(dst, "encryptionkey.img.qcow2")} {
		run(img, "compare", "-f", "raw", "-F", "qcow2", expected[n], p)
		run(img, "check", "-f", "qcow2", p)
		var chain []struct {
			Backing string `json:"backing-filename"`
			Format  string `json:"format"`
		}
		wantBacking := "userdata.img"
		if n == 1 {
			wantBacking, e = filepath.Rel(dst, c.KeyBase)
			if e != nil {
				t.Fatal(e)
			}
		}
		if e = json.Unmarshal(run(img, "info", "--output=json", "--backing-chain", p), &chain); e != nil || len(chain) != 2 || chain[1].Format != "raw" || filepath.Clean(chain[0].Backing) != wantBacking {
			t.Fatalf("chain: %+v %v", chain, e)
		}
	}
	cancelDst := filepath.Join(dstroot, "avd", "mas_8.avd")
	ictx, stop := context.WithCancel(tctx)
	defer stop()
	if e = Install(ictx, cancelDst, func(stage string) error {
		return c.Restore(ictx, r, stage, func(done, total int64) { stop() }, nil)
	}, func() error {
		t.Fatal("canceled import published the new slot")
		return nil
	}); !errors.Is(e, context.Canceled) {
		t.Fatalf("cancel mid-import: %v", e)
	}
	// Model a failed removal of the final merge scratch after qemu-img exits:
	// the complete images must not be registered on a cleanup error either.
	c.Tool = func(ctx context.Context, limit time.Duration, a ...string) ([]byte, []byte, int, error) {
		o, se, rc, e := tool(ctx, limit, a...)
		if e == nil && rc == 0 && a[0] == "compare" {
			scratch := a[5]
			if opts, ok := strings.CutPrefix(scratch, "json:"); ok {
				var spec struct{ File struct{ Filename string } }
				if err := json.Unmarshal([]byte(opts), &spec); err != nil {
					t.Fatal(err)
				}
				scratch = spec.File.Filename
			}
			if filepath.Base(scratch) != "merge.raw" || filepath.Dir(filepath.Dir(scratch)) != filepath.Dir(dst) {
				t.Fatalf("unexpected scratch path %q", scratch)
			}
			if err := os.Remove(scratch); err != nil {
				t.Fatal(err)
			}
			testWrite(t, filepath.Join(scratch, "still-in-use"), []byte("ordinary test fixture"))
		}
		return o, se, rc, e
	}
	if e = Install(tctx, cancelDst, func(stage string) error { return c.Restore(tctx, r, stage, nil, nil) }, func() error {
		t.Fatal("restore published after scratch removal failed")
		return nil
	}); e == nil {
		t.Fatal("scratch removal failure was ignored")
	}
	c.Tool = tool
	if entries, e := os.ReadDir(filepath.Dir(dst)); e != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(dst) {
		t.Fatalf("cancellation/cleanup failure left a partial instance or scratch directory: %v, %v", entries, e)
	}
	// A damaged payload with a bad CRC is rejected without handing an untrusted disk to qemu.
	z, e := zip.OpenReader(bak)
	if e != nil {
		t.Fatal(e)
	}
	o, e := z.File[len(z.File)-1].DataOffset()
	if e != nil {
		t.Fatal(e)
	}
	z.Close()
	b[o] ^= 1
	bad := filepath.Join(dir, "damaged.modavd")
	testWrite(t, bad, b)
	rd, e := c.Open(bad)
	if e != nil {
		t.Fatal(e)
	}
	defer rd.Close()
	empty := t.TempDir()
	if e = c.Restore(tctx, rd, empty, nil, nil); e == nil {
		t.Fatal("damaged archive succeeded")
	}
}

func TestInstallPublishesOnceAndRollsBack(t *testing.T) {
	for _, mode := range []string{"success", "disk error", "cancel", "name taken", "registration error"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			dst := filepath.Join(home, "mas_2.avd")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sibling := filepath.Join(home, "mas_1.avd", "keep")
			testWrite(t, sibling, []byte("unchanged"))
			invoked := false
			err := Install(ctx, dst, func(stage string) error {
				if _, e := os.Stat(dst); !errors.Is(e, os.ErrNotExist) {
					t.Fatal("published before disks were ready")
				}
				testWrite(t, filepath.Join(stage, "userdata.img"), []byte("data"))
				switch mode {
				case "disk error":
					return errors.New("copy failed")
				case "cancel":
					cancel()
				case "name taken":
					testWrite(t, filepath.Join(dst, "reserved"), []byte("another creator"))
				}
				return nil
			}, func() error {
				invoked = true
				if _, e := os.Stat(filepath.Join(dst, "userdata.img")); e != nil {
					t.Fatal("registration cannot see prepared disks")
				}
				if mode == "registration error" {
					return errors.New("registration failed")
				}
				return nil
			})
			if (err == nil) != (mode == "success") || (invoked != (mode == "success" || mode == "registration error")) {
				t.Fatalf("err=%v registered=%v", err, invoked)
			}
			if mode == "name taken" {
				b, _ := os.ReadFile(filepath.Join(dst, "reserved"))
				if string(b) != "another creator" {
					t.Fatal("existing slot was overwritten")
				}
			} else if mode != "success" {
				if _, e := os.Stat(dst); !errors.Is(e, os.ErrNotExist) {
					t.Fatal("partial instance remained")
				}
			}
			b, _ := os.ReadFile(sibling)
			if string(b) != "unchanged" {
				t.Fatal("other slot changed")
			}
			left, _ := filepath.Glob(filepath.Join(home, ".modavd-import-*"))
			if len(left) != 0 {
				t.Fatal(left)
			}
		})
	}
}

func testRestoreTool(t *testing.T) Tool {
	t.Helper()
	img := os.Getenv("MODAVD_TEST_QEMU_IMG")
	if img == "" {
		var err error
		img, err = exec.LookPath("qemu-img")
		if err != nil {
			t.Skip("qemu-img not installed")
		}
	}
	return func(ctx context.Context, _ time.Duration, args ...string) ([]byte, []byte, int, error) {
		b, err := exec.CommandContext(ctx, img, args...).CombinedOutput()
		if err != nil {
			t.Logf("%s: %s", args[0], b)
		}
		return b, nil, 0, err
	}
}

func TestRestoreSparseDisk(t *testing.T) {
	// The packaged qemu-img 2.12 starts allocating clusters in holes
	// beyond 2 GiB. Also cover an overlay larger than its backing file.
	const size int64 = 4 << 30
	for _, tc := range []struct {
		name string
		base int64
	}{{"same-size", size}, {"grown", 1 << 20}} {
		t.Run(tc.name, func(t *testing.T) {
			key := make([]byte, 1<<20)
			c := testCodec(t, key)
			c.Tool = testRestoreTool(t)
			m := Manifest{Version: Version, Image: c.ImageID, Sizes: [3]int64{tc.base, size, int64(len(key))}}
			path := testZIP(t, t.TempDir(), m, []string{"base/0000000000000000", "data/00000000ffff0000"})
			r, err := c.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			dst := t.TempDir()
			if err = c.Restore(t.Context(), r, dst, nil, nil); err != nil {
				t.Fatal(err)
			}
			overlay := filepath.Join(dst, "userdata.img.qcow2")
			n, err := c.info(t.Context(), overlay, filepath.Join(dst, "userdata.img"))
			if err != nil || n != size {
				t.Fatalf("virtual size %d, want %d: %v", n, size, err)
			}
			st, err := os.Stat(overlay)
			if err != nil {
				t.Fatal(err)
			}
			// Plenty of room for qcow2 metadata, but not the extra 64 MiB
			// written by convert -B on a nearly empty 4 GiB disk.
			if st.Size() > 16<<20 {
				t.Fatalf("sparse disk grew to %d bytes", st.Size())
			}
			t.Logf("sparse 4 GiB overlay: %d bytes", st.Size())
		})
	}
}

func TestRestoreAgainstNonzeroBacking(t *testing.T) {
	tool := testRestoreTool(t)
	key := bytes.Repeat([]byte{0x42}, 1<<20)
	c := testCodec(t, key)
	rebuilding := false
	c.Tool = func(ctx context.Context, limit time.Duration, args ...string) ([]byte, []byte, int, error) {
		if !rebuilding {
			t.Fatal("rebuilding was not announced before running qemu-img")
		}
		return tool(ctx, limit, args...)
	}
	m := Manifest{Version: 2, Settings: Settings{DataEncryption: "none"}, Image: c.ImageID, Sizes: [3]int64{1 << 20, 1 << 20, 1 << 20}}
	// Zero the first 64 KiB in both layers. An inherited nonzero byte on
	// either disk would make Restore's qemu-img compare fail.
	p := testZIP(t, t.TempDir(), m, []string{
		"base/0000000000000000", "base/0000000000020000",
		"data/0000000000000000/0000000000010000", "key/0000000000000000/0000000000010000", "key/0000000000020000",
	})
	r, err := c.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	dst := t.TempDir()
	if err = c.Restore(t.Context(), r, dst, func(_, _ int64) {
		if rebuilding {
			t.Fatal("transfer progress after rebuild started")
		}
	}, func() {
		if rebuilding {
			t.Fatal("duplicate rebuild notification")
		}
		rebuilding = true
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"userdata.img.qcow2", "encryptionkey.img.qcow2"} {
		output := filepath.Join(t.TempDir(), "readback.raw")
		if _, err = c.cmd(t.Context(), "convert", "-f", "qcow2", "-O", "raw", filepath.Join(dst, name), output); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		want := make([]byte, 1<<20)
		if name == "userdata.img.qcow2" {
			copy(want[128<<10:], "foo")
		} else {
			copy(want[64<<10:], key[64<<10:])
			copy(want[128<<10:], "foo")
		}
		if !bytes.Equal(b, want) {
			t.Fatalf("restored bytes differ for %s", name)
		}
	}
}
