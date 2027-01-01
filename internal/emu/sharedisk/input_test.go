package sharedisk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
)

func TestOnlyInputMayHaveLeakedClusters(t *testing.T) {
	const leak = `{"format":"qcow2","leaks":1,"check-errors":0}`
	for _, tc := range []struct {
		code   int
		report string
		ok     bool
	}{
		{3, leak, true},
		{2, leak, false},
		{3, `{"format":"qcow2","leaks":1,"check-errors":1}`, false},
		{3, `{"format":"qcow2","leaks":1,"check-errors":0,"corruptions":1}`, false},
		{3, `{"format":"qcow2","leaks":1}`, false},
		{3, "", false},
		{3, `{}`, false},
	} {
		v := Volume{Run: func(context.Context, time.Duration, ...string) ([]byte, []byte, int, error) {
			return []byte(tc.report), nil, tc.code, nil
		}}
		if leaky, err := v.checkSource(t.Context(), "input"); (err == nil) != tc.ok || leaky != tc.ok {
			t.Fatalf("check %d %q: leaky=%v err=%v", tc.code, tc.report, leaky, err)
		}
		if err := v.check(t.Context(), "staged"); err == nil {
			t.Fatal("accepted unhealthy output")
		}
	}
}

func TestCloneWithLeakedSource(t *testing.T) {
	for _, name := range []string{"private", "shared", "sdk-seed"} {
		t.Run(name, func(t *testing.T) {
			shared := name == "shared"
			format := "raw"
			if name == "sdk-seed" {
				format = "qcow2"
			}
			v := testVolume(t, filepath.Join(t.TempDir(), "mas_1.avd"), format)
			expected := seed(t, v, format, false)
			leaky := v.Overlay
			if name == "sdk-seed" {
				leaky = v.Local
			}
			v.CopyBase = copyTestSeed
			if shared {
				perform(t, v, "share")
			}
			orig := v.Run
			v.Run = func(ctx context.Context, d time.Duration, args ...string) ([]byte, []byte, int, error) {
				if args[0] == "check" && args[len(args)-1] == leaky {
					return []byte(`{"format":"qcow2","leaks":1,"check-errors":0}`), nil, 3, nil
				}
				return orig(ctx, d, args...)
			}
			p, err := v.Prepare(t.Context(), "clone")
			mustSwap(t, err)
			defer p.Close()
			if p.Image() == v.Overlay || p.pending != nil {
				t.Fatal("published the leaking layer")
			}
			run(t, v, "check", "-q", "-f", "qcow2", p.Image())
			run(t, v, "compare", "-q", "-f", "raw", "-F", "qcow2", expected, p.Image())
			mustSwap(t, p.Commit(t.Context()))
			if p.ChangedSource() == shared {
				t.Fatalf("changed source=%v", p.ChangedSource())
			}
		})
	}
}

func TestDetachReserveAfterRebase(t *testing.T) {
	v := testVolume(t, filepath.Join(t.TempDir(), "mas_1.avd"), "raw")
	expected := seed(t, v, "raw", false)
	id := perform(t, v, "share").Object
	orig := v.Run
	// The available space drops only after the new layer was written.
	free := uint64(20 << 30)
	v.Free = func(string) (uint64, error) { return free, nil }
	v.Run = func(ctx context.Context, d time.Duration, args ...string) ([]byte, []byte, int, error) {
		if args[0] == "compare" {
			free = 1 << 30
		}
		return orig(ctx, d, args...)
	}
	p, err := v.Prepare(t.Context(), "detach")
	if p != nil {
		p.Close()
	}
	if err == nil || errs.DetailsOf(err)[errs.Reason] != "disk_space" {
		t.Fatalf("low space after rebase: %v", err)
	}
	free, v.Run = 20<<30, orig
	if actual, e := Current(v.Overlay); e != nil || actual != id {
		t.Fatalf("source changed: %q %v", actual, e)
	}
	run(t, v, "compare", "-q", "-f", "raw", "-F", "qcow2", expected, v.Overlay)
	perform(t, v, "detach")
}

func TestUnindexedDetachUsesAllocation(t *testing.T) {
	// Simulate a 256 GiB logical seed on a volume with modest free space.
	// The test never materializes that size on the host.
	dir := t.TempDir()
	o := object{dir: dir, Seed: "userdata.img", SeedLength: 256 << 30, Virtual: 256 << 30}
	for _, file := range []string{objectImage, o.Seed} {
		mustSwap(t, os.WriteFile(o.path(file), []byte("nonempty"), 0600))
	}
	n, err := o.estimate()
	mustSwap(t, err)
	if n < 0 || n >= 1<<20 {
		t.Fatalf("billed holes: %d", n)
	}
	o.Content = strings.Repeat("a", 64)
	o.Blocks = 4
	if n, err = o.estimate(); err != nil || n != 4*cluster {
		t.Fatalf("ignored block index: %d %v", n, err)
	}
}
