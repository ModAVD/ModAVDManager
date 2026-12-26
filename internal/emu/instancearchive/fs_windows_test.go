//go:build windows

package instancearchive

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/root"
)

func TestWindowsRawAllocationSkipsCoarseMapHoles(t *testing.T) {
	const size = 128 << 20
	p := filepath.Join(t.TempDir(), "sparse.img")
	f, e := newSparse(p, size)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	for _, at := range []int64{0, 90 << 20} {
		if _, e := f.WriteAt([]byte{7}, at); e != nil {
			t.Fatal(e)
		}
	}
	if e = f.Sync(); e != nil {
		t.Fatal(e)
	}
	c := Codec{Tool: func(_ context.Context, _ time.Duration, _ ...string) ([]byte, []byte, int, error) {
		return []byte(`[{"start":0,"length":134217728,"offset":0,"depth":0,"zero":false,"data":true}]`), nil, 0, nil
	}}
	plan, e := c.plan(t.Context(), p, "raw", size)
	if e != nil || len(plan.runs) != 2 || plan.runs[0].off != 0 || plan.runs[1].off != 90<<20 || plan.bytes > 1<<20 {
		t.Fatalf("coarse map was not intersected with real sparse ranges: %+v, %v", plan, e)
	}
}

func TestWindowsRawInputKeepsLocalPath(t *testing.T) {
	path := `D:\avd,cache.direct=off\temp dir\merge.raw`
	payload, ok := strings.CutPrefix(rawInput(path), "json:")
	var spec struct {
		Driver string
		File   struct {
			Driver, Filename string
			Cache            struct{ Direct bool }
		}
	}
	if !ok || json.Unmarshal([]byte(payload), &spec) != nil || spec.Driver != "raw" ||
		spec.File.Driver != "file" || spec.File.Filename != path || !spec.File.Cache.Direct {
		t.Fatalf("unexpected qemu-img raw input: %s", payload)
	}
}

// Unlike the sparse round trip, this fixture uses only the packaged qemu-img.
// The source key has an absolute backing outside the external data folder.
func TestExternalStorageArchive(t *testing.T) {
	img := os.Getenv("MODAVD_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("set MODAVD_TEST_QEMU_IMG to test the bundled disk tool")
	}
	ctx := t.Context()
	r := &root.Root{Dir: t.TempDir()}
	if err := os.Mkdir(r.AvdHome(), 0700); err != nil {
		t.Fatal(err)
	}
	parent, err := os.MkdirTemp(os.Getenv("MODAVD_TEST_STORAGE_PARENT"), "external-avd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(parent) })
	src := filepath.Join(parent, "mas_1.avd")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterStorage(1, src); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{42}, 1<<20)
	c := Codec{KeyBase: filepath.Join(r.SDK(), "images", "encryptionkey.img"), KeyPin: testPin(key), ImageID: "synthetic"}
	c.Tool = func(ctx context.Context, _ time.Duration, args ...string) ([]byte, []byte, int, error) {
		out, err := exec.CommandContext(ctx, img, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("qemu-img %v: %s %v", args, out, err)
		}
		return out, nil, 0, nil
	}
	testWrite(t, c.KeyBase, key)
	data := filepath.Join(src, "userdata.img")
	testWrite(t, data, bytes.Repeat([]byte{11}, 2<<20))
	for _, base := range []string{data, c.KeyBase} {
		raw := filepath.Join(r.Dir, filepath.Base(base))
		b, err := os.ReadFile(base)
		if err != nil {
			t.Fatal(err)
		}
		clear(b[:65536])
		testWrite(t, raw, b)
		dest := filepath.Join(src, filepath.Base(base)+".qcow2")
		_, err = c.cmd(ctx, "convert", "-f", "raw", "-O", "qcow2", "-o", "backing_fmt=raw", "-B", base, rawInput(raw), dest)
		if err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(r.Dir, "copy.modavd")
	if err := c.Write(ctx, r.InstanceDir(1), archive, Settings{DataEncryption: "none"}, nil); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(archive); err != nil || bytes.Contains(b, []byte(root.StorageOwner)) || bytes.Contains(b, []byte(parent)) {
		t.Fatalf("private source path or marker in archive: %v", err)
	}
	if err := os.Rename(src, src+".offline"); err != nil {
		t.Fatal(err)
	}
	a, err := c.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	dst := r.DefaultInstanceDir(2)
	if err := Install(ctx, dst, func(stage string) error { return c.Restore(ctx, a, stage, nil, nil) }, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"userdata.img", "encryptionkey.img"} {
		if _, err := c.cmd(ctx, "compare", "-f", "raw", "-F", "qcow2", rawInput(filepath.Join(r.Dir, name)), filepath.Join(dst, name+".qcow2")); err != nil {
			t.Fatal(err)
		}
	}
}
