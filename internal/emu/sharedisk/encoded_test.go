package sharedisk

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/errs"
)

func TestMappedClusterCharges(t *testing.T) {
	// Mixed depths can split one 64 KiB output cluster into several
	// non-contiguous fragments. A raw backend may also report holes as data.
	runs := []extent{
		{Length: 512, Data: true, Compressed: true},
		{Start: 512, Length: 512, Zero: true},
		{Start: 1024, Length: cluster, Data: true},
		{Start: 1024 + cluster, Length: 256 << 30, Data: true, Depth: 1},
	}
	if n := mappedBytes(runs, 0); n != 2*cluster {
		t.Fatalf("expanded length %d", n)
	}
	seed := stageFile(t, t.TempDir(), "userdata.img")
	got, err := snapshotBytes(t.Context(), runs, 0, seed)
	mustSwap(t, err)
	if got != 3*cluster {
		t.Fatalf("billed a sparse raw extent: %d", got)
	}
}

func TestSparseRawClusterBudget(t *testing.T) {
	root := t.TempDir()
	v := testVolume(t, filepath.Join(root, "mas_1.avd"), "raw")
	const size = 32 << 20
	// A single byte every 64 KiB occupies only 2 MiB on a 4 KiB sparse
	// filesystem. The decoded qcow2 still needs all 32 MiB of data.
	writeSeed := func(path string) {
		t.Helper()
		f, err := os.Create(path)
		mustSwap(t, err)
		defer f.Close()
		mustSwap(t, f.Truncate(size))
		for i := int64(0); i < size; i += cluster {
			_, err := f.WriteAt([]byte{77}, i)
			mustSwap(t, err)
		}
		mustSwap(t, f.Sync())
	}
	writeSeed(v.Local)
	n, err := rawClusterBytes(t.Context(), v.Local)
	if err != nil || n != size {
		t.Fatalf("raw expansion = %d, %v", n, err)
	}
	v.CopyBase = func(_ context.Context, _, to string) error {
		writeSeed(to)
		return nil
	}
	top := stageFile(t, root, "compressed.raw")
	mustSwap(t, os.Truncate(top, size))
	run(t, v, "convert", "-c", "-f", "raw", "-O", "qcow2", top, v.Overlay)
	run(t, v, "rebase", "-u", "-f", "qcow2", "-F", "raw", "-b", filepath.Base(v.Local), v.Overlay)
	id := perform(t, v, "clone").Object
	low := v
	low.Free = func(string) (uint64, error) { return (2 << 30) + (72 << 20), nil }
	// Matching seeds need only the small upper-layer difference.
	p, err := low.Prepare(t.Context(), "detach")
	mustSwap(t, err)
	p.Close()
	low.Run = func(ctx context.Context, d time.Duration, args ...string) ([]byte, []byte, int, error) {
		if args[0] == "convert" || args[0] == "rebase" {
			t.Fatalf("reached disk write before checking space: %q", args)
		}
		return v.Run(ctx, d, args...)
	}
	dst := testVolume(t, filepath.Join(root, "mas_2.avd"), "raw")
	if err := low.PrivateCopy(t.Context(), dst.Overlay); errs.DetailsOf(err)[errs.Reason] != "disk_space" {
		t.Fatalf("different raw backing: %v", err)
	}
	// Same sparse layout, different bytes. A range match is insufficient.
	f, err := os.OpenFile(v.Local, os.O_RDWR, 0)
	mustSwap(t, err)
	_, err = f.WriteAt([]byte{91}, size-cluster)
	mustSwap(t, err)
	mustSwap(t, f.Close())
	for _, action := range []string{"detach", "verify-shared"} {
		p, err := low.Prepare(t.Context(), action)
		if p != nil {
			p.Close()
		}
		if errs.DetailsOf(err)[errs.Reason] != "disk_space" {
			t.Fatalf("%s: %v", action, err)
		}
	}
	if got, err := Current(v.Overlay); err != nil || got != id {
		t.Fatalf("lost shared disk: %s %v", got, err)
	}
	if !perform(t, v, "verify-shared").IndexCreated {
		t.Fatal("index retry failed")
	}
}

func TestCompressedSnapshot(t *testing.T) {
	for _, compressed := range []string{"layer", "seed"} {
		t.Run(compressed, func(t *testing.T) {
			root := t.TempDir()
			v := testVolume(t, filepath.Join(root, "mas_1.avd"), "qcow2")
			v.CopyBase = copyTestSeed
			expected := seed(t, v, "qcow2", false)
			plain, err := v.buildIndex(t.Context(), 32<<20, v.Overlay, v.Local)
			mustSwap(t, err)
			if compressed == "layer" {
				run(t, v, "convert", "-c", "-f", "raw", "-O", "qcow2", expected, v.Overlay)
				run(t, v, "rebase", "-u", "-f", "qcow2", "-F", "qcow2", "-b", filepath.Base(v.Local), v.Overlay)
			} else {
				run(t, v, "convert", "-c", "-f", "raw", "-O", "qcow2", expected, v.Local)
				run(t, v, "create", "-q", "-u", "-f", "qcow2", "-F", "qcow2", "-b", filepath.Base(v.Local), v.Overlay, "32M")
			}
			id := perform(t, v, "clone").Object
			before, err := inspect(root, id)
			mustSwap(t, err)
			if before.checksum() != "" {
				t.Fatal("expected an unindexed snapshot")
			}
			// The compressed files fit, but 70 expanded clusters would
			// exceed this budget. No conversion or rebase may start.
			low := v
			low.Free = func(string) (uint64, error) { return (2 << 30) + (66 << 20), nil }
			low.Run = func(ctx context.Context, d time.Duration, args ...string) ([]byte, []byte, int, error) {
				if args[0] == "convert" || args[0] == "create" || args[0] == "rebase" {
					t.Fatalf("low space reached %q", args)
				}
				return v.Run(ctx, d, args...)
			}
			for _, action := range []string{"detach", "verify-shared"} {
				p, err := low.Prepare(t.Context(), action)
				if p != nil {
					p.Close()
				}
				if errs.DetailsOf(err)[errs.Reason] != "disk_space" {
					t.Fatalf("%s: %v", action, err)
				}
			}
			dst := testVolume(t, filepath.Join(root, "mas_2.avd"), "qcow2")
			mustSwap(t, copyTestSeed(t.Context(), v.Local, dst.Local))
			if err := low.PrivateCopy(t.Context(), dst.Overlay); errs.DetailsOf(err)[errs.Reason] != "disk_space" {
				t.Fatalf("private copy: %v", err)
			}
			mustSwap(t, v.PrivateCopy(t.Context(), dst.Overlay))
			if r := perform(t, v, "verify-shared"); r.Verified || !r.IndexCreated || r.Content != plain.id {
				t.Fatalf("wrong baseline: %+v", r)
			}
			if r := perform(t, v, "verify-shared"); !r.Verified || r.IndexCreated || r.Content != plain.id {
				t.Fatalf("failed to verify: %+v", r)
			}
			perform(t, v, "detach")
			run(t, v, "compare", "-q", "-f", "raw", "-F", "qcow2", expected, v.Overlay)
			run(t, dst, "compare", "-q", "-f", "raw", "-F", "qcow2", expected, dst.Overlay)
			if entries, err := os.ReadDir(filepath.Join(root, poolName)); err != nil || len(entries) != 0 {
				t.Fatalf("leftover stages: %v %v", entries, err)
			}
		})
	}
}

func TestCancelCompressedIndex(t *testing.T) {
	root := t.TempDir()
	v := testVolume(t, filepath.Join(root, "mas_1.avd"), "raw")
	expected := seed(t, v, "raw", false)
	run(t, v, "convert", "-c", "-f", "raw", "-O", "qcow2", expected, v.Overlay)
	run(t, v, "rebase", "-u", "-f", "qcow2", "-F", "raw", "-b", filepath.Base(v.Local), v.Overlay)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	interrupted := v
	interrupted.Run = func(ctx context.Context, d time.Duration, args ...string) ([]byte, []byte, int, error) {
		out, se, code, err := v.Run(ctx, d, args...)
		if args[0] == "convert" && code == 0 && err == nil {
			cancel()
		}
		return out, se, code, err
	}
	if p, err := interrupted.Prepare(ctx, "share"); p != nil || errs.CodeOf(err) != errs.Canceled {
		if p != nil {
			p.Close()
		}
		t.Fatalf("canceled decode: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(root, poolName)); err != nil || len(entries) != 0 {
		t.Fatalf("retained decode: %v %v", entries, err)
	}
	run(t, v, "compare", "-q", "-f", "raw", "-F", "qcow2", expected, v.Overlay)
	perform(t, v, "share")
	if !perform(t, v, "verify-shared").Verified {
		t.Fatal("could not verify after retry")
	}
}
