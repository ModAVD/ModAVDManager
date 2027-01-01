package sharedisk

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
)

func testVolume(t *testing.T, dir, format string) Volume {
	t.Helper()
	exe, err := exec.LookPath("qemu-img")
	if err != nil {
		t.Skip("qemu-img is not on PATH")
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := "userdata.img"
	if format == "qcow2" {
		name = "userdata-qemu.img"
	}
	v := Volume{
		Local: filepath.Join(dir, name), Overlay: filepath.Join(dir, name+".qcow2"),
		Free: func(string) (uint64, error) { return 20 << 30, nil },
		Run: func(ctx context.Context, _ time.Duration, a ...string) ([]byte, []byte, int, error) {
			out, se, state, e := host.RunBound(ctx, exe, a...)
			if state == nil {
				return nil, nil, -1, e
			}
			return out, se, state.ExitCode(), nil
		},
	}
	run(t, v, "create", "-q", "-f", format, v.Local, "32M")
	return v
}

func run(t *testing.T, v Volume, a ...string) {
	t.Helper()
	if _, err := v.command(t.Context(), a...); err != nil {
		t.Fatal(err)
	}
}

func seed(t *testing.T, v Volume, format string, diverged bool) string {
	t.Helper()
	raw := filepath.Join(t.TempDir(), "expected.raw")
	f, err := os.Create(raw)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 70 {
		if diverged && i == 3 {
			continue
		}
		data := make([]byte, cluster)
		for j := range data {
			data[j] = byte(i + 1)
		}
		if diverged && i == 7 {
			data[0] = 213
		}
		if _, err = f.WriteAt(data, int64(2*i+1)*cluster); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.Truncate(32 << 20); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	run(t, v, "convert", "-f", "raw", "-O", "qcow2", raw, v.Overlay)
	run(t, v, "rebase", "-u", "-f", "qcow2", "-F", format, "-b", filepath.Base(v.Local), v.Overlay)
	return raw
}

func perform(t *testing.T, v Volume, action string) Result {
	t.Helper()
	p, err := v.Prepare(t.Context(), action)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err = p.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	return p.Result
}

func TestRealImages(t *testing.T) {
	for _, format := range []string{"raw", "qcow2"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			a := testVolume(t, filepath.Join(dir, "mas_0.avd"), format)
			b := testVolume(t, filepath.Join(dir, "mas_1.avd"), format)
			c := testVolume(t, filepath.Join(dir, "mas_2.avd"), format)
			src := seed(t, a, format, false)
			other := seed(t, b, format, true)
			seed(t, c, format, false)
			first := perform(t, a, "share")
			if !first.NewObject || !validID(first.Object) || first.OverlayBytes >= first.BeforeBytes {
				t.Fatalf("%+v", first)
			}
			if got, err := Current(a.Overlay); err != nil || got != first.Object {
				t.Fatalf("%q %v", got, err)
			}
			if !perform(t, a, "verify-shared").Verified {
				t.Fatal("not verified")
			}
			partial := perform(t, b, "share")
			if partial.NewObject || partial.Object != first.Object || partial.MatchedBytes != 68*cluster || partial.OverlayBytes >= partial.BeforeBytes {
				t.Fatalf("diverged: %+v", partial)
			}
			exact := perform(t, c, "share")
			if exact.NewObject || exact.Object != first.Object || exact.MatchedBytes != 70*cluster {
				t.Fatalf("duplicate: %+v", exact)
			}
			run(t, a, "compare", "-f", "raw", "-F", "qcow2", src, a.Overlay)
			run(t, b, "compare", "-f", "raw", "-F", "qcow2", other, b.Overlay)
			orig := a.Run
			a.Run = func(ctx context.Context, d time.Duration, args ...string) ([]byte, []byte, int, error) {
				if args[0] != "info" && args[0] != "check" {
					t.Fatalf("fast path ran %q", args)
				}
				return orig(ctx, d, args...)
			}
			if got := perform(t, a, "share"); got.Object != first.Object || got.NewObject {
				t.Fatal(got)
			}
			a.Run = orig
			finish, err := GuardRemoval(dir, filepath.Dir(a.Overlay))
			if err != nil || finish == nil {
				t.Fatal("no deletion guard", err)
			}
			if _, err := a.Prepare(t.Context(), "shared"); errs.CodeOf(err) != errs.Busy {
				t.Fatalf("pool not locked during deletion: %v", err)
			}
			if err := os.RemoveAll(filepath.Dir(a.Overlay)); err != nil {
				_ = finish()
				t.Fatal(err)
			}
			if err := finish(); err != nil {
				t.Fatal(err)
			}
			run(t, c, "compare", "-f", "raw", "-F", "qcow2", src, c.Overlay)
			if got := perform(t, b, "detach"); got.Object != "" {
				t.Fatal(got)
			}
			run(t, b, "compare", "-f", "raw", "-F", "qcow2", other, b.Overlay)
			if got := perform(t, c, "detach"); got.Object != "" {
				t.Fatal(got)
			}
			run(t, c, "compare", "-f", "raw", "-F", "qcow2", src, c.Overlay)
			if _, err := os.Stat(filepath.Join(dir, poolName, first.Object)); !os.IsNotExist(err) {
				t.Fatal("last reference did not collect object", err)
			}
		})
	}
}

func TestAbortAndCorruption(t *testing.T) {
	dir := t.TempDir()
	v := testVolume(t, filepath.Join(dir, "mas_8.avd"), "qcow2")
	raw := seed(t, v, "qcow2", false)
	before, _ := os.Stat(v.Overlay)
	limited := v
	limited.Free = func(string) (uint64, error) { return 1, nil }
	if _, err := limited.Prepare(t.Context(), "share"); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("space: %v", err)
	}
	p, err := v.Prepare(t.Context(), "share")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = v.Prepare(t.Context(), "share"); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("lock: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = p.Commit(ctx); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("cancellation: %v", err)
	}
	p.Close()
	if err = unchanged(v.Overlay, before); err != nil {
		t.Fatal(err)
	}
	if items, err := os.ReadDir(filepath.Join(dir, poolName)); err != nil || len(items) > 0 {
		t.Fatalf("canceled objects %v %v", items, err)
	}
	run(t, v, "compare", "-f", "raw", "-F", "qcow2", raw, v.Overlay)
	fail := v
	fail.Run = func(ctx context.Context, d time.Duration, a ...string) ([]byte, []byte, int, error) {
		if a[0] == "compare" {
			return nil, nil, 1, nil
		}
		return v.Run(ctx, d, a...)
	}
	if _, err = fail.Prepare(t.Context(), "share"); err == nil {
		t.Fatal("mismatched image accepted")
	}
	if err = unchanged(v.Overlay, before); err != nil {
		t.Fatal(err)
	}
	r := perform(t, v, "share")
	obj, err := inspect(dir, r.Object)
	if err != nil {
		t.Fatal(err)
	}
	index := obj.path(objectIndex)
	data, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err = os.WriteFile(index, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = v.Prepare(t.Context(), "verify-shared"); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal("bad index passed", err)
	}
	if err = os.Rename(obj.path(objectImage), filepath.Join(dir, "missing")); err != nil {
		t.Fatal(err)
	}
	if _, err = Current(v.Overlay); err == nil || !errors.Is(err, os.ErrNotExist) && errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatal("missing base passed", err)
	}
}

func TestSnapshotFastPath(t *testing.T) {
	for _, format := range []string{"raw", "qcow2"} {
		t.Run(format, func(t *testing.T) {
			root := t.TempDir()
			a := testVolume(t, filepath.Join(root, "mas_8.avd"), format)
			b := testVolume(t, filepath.Join(root, "mas_9.avd"), format)
			src := seed(t, a, format, false)
			other := seed(t, b, format, true)
			orig, _ := regular(a.Overlay)
			a.CopyBase = copyTestSeed
			old := a.Run
			a.Run = func(ctx context.Context, d time.Duration, args ...string) ([]byte, []byte, int, error) {
				switch args[0] {
				case "info", "create", "check":
				default:
					t.Fatalf("full disk operation %q", args)
				}
				return old(ctx, d, args...)
			}
			p, err := a.Prepare(t.Context(), "clone")
			if err != nil {
				t.Fatal(err)
			}
			if !p.Result.NewObject || p.Result.Content != "" || p.pending == nil {
				t.Fatal(p.Result)
			}
			if _, err := os.Lstat(filepath.Join(root, poolName, p.Result.Object)); !os.IsNotExist(err) {
				t.Fatal("published before commit", err)
			}
			p.Close()
			if err = unchanged(a.Overlay, orig); err != nil {
				t.Fatal(err)
			}
			result := perform(t, a, "clone")
			obj, err := inspect(root, result.Object)
			if err != nil {
				t.Fatal(err)
			}
			st, err := regular(obj.path(objectImage))
			if err != nil || !transferred(orig, st) || st.Mode().Perm()&0222 != 0 {
				t.Fatalf("not sealed %v %v", st, err)
			}
			if second := perform(t, a, "clone"); second.NewObject || second.Content != "" || result.Object != second.Object {
				t.Fatal(second)
			}
			held, err := a.Prepare(t.Context(), "shared")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = GuardRemoval(root, filepath.Dir(a.Overlay)); errs.CodeOf(err) != errs.Busy {
				t.Fatalf("deletion allowed during pool update: %v", err)
			}
			held.Close()
			finish, err := GuardRemoval(root, filepath.Dir(a.Overlay))
			if err != nil || finish == nil {
				t.Fatalf("expected deletion guard: %v", err)
			}
			if err = finish(); err != nil {
				t.Fatal(err)
			}
			a.Run = old
			run(t, a, "compare", "-f", "raw", "-F", "qcow2", src, a.Overlay)
			if err = RequirePrivate(8, a.Overlay); errs.CodeOf(err) != errs.Unsupported {
				t.Fatal(err)
			}
			different := perform(t, b, "share")
			if different.MatchedBytes != 68*cluster || different.Object != result.Object || !validID(different.Content) {
				t.Fatalf("lazy lookup: %+v", different)
			}
			if !perform(t, a, "verify-shared").Verified {
				t.Fatal("snapshot failed verification")
			}
			run(t, b, "compare", "-f", "raw", "-F", "qcow2", other, b.Overlay)
			if err = os.Rename(a.Overlay, a.Overlay+".moved"); err != nil {
				t.Fatal(err)
			}
			if _, err = Current(a.Overlay); err == nil {
				t.Fatal("lost overlay treated as uninitialized")
			}
			if err = os.Rename(a.Overlay+".moved", a.Overlay); err != nil {
				t.Fatal(err)
			}
			perform(t, a, "detach")
			perform(t, b, "detach")
			run(t, a, "compare", "-f", "raw", "-F", "qcow2", src, a.Overlay)
			if _, err = os.Stat(obj.dir); !os.IsNotExist(err) {
				t.Fatal("snapshot not collected", err)
			}
		})
	}
}

func copyTestSeed(_ context.Context, from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, 0600)
}

func TestIndexedSnapshotAndIndependentClone(t *testing.T) {
	for _, format := range []string{"raw", "qcow2"} {
		t.Run(format, func(t *testing.T) {
			root := t.TempDir()
			a := testVolume(t, filepath.Join(root, "mas_8.avd"), format)
			expected := seed(t, a, format, false)
			a.CopyBase = copyTestSeed
			old := a.Run
			a.Run = func(ctx context.Context, d time.Duration, args ...string) ([]byte, []byte, int, error) {
				if args[0] == "convert" {
					t.Fatalf("rewrote indexed source with %q", args)
				}
				return old(ctx, d, args...)
			}
			result := perform(t, a, "share")
			if !result.NewObject || !result.IndexCreated || result.Verified ||
				result.Object != result.Content || !validID(result.Content) || result.IndexBytes == 0 {
				t.Fatalf("missing index: %+v", result)
			}
			a.Run = old
			if !perform(t, a, "verify-shared").Verified {
				t.Fatal("initial content index did not verify")
			}
			b := testVolume(t, filepath.Join(root, "mas_9.avd"), format)
			if err := a.PrivateCopy(t.Context(), b.Overlay); err != nil {
				t.Fatal(err)
			}
			if id, err := Current(b.Overlay); id != "" || err != nil {
				t.Fatalf("private copy still shared: %q %v", id, err)
			}
			finish, err := GuardRemoval(root, filepath.Dir(a.Overlay))
			if err != nil || finish == nil {
				t.Fatal("no deletion guard", err)
			}
			if _, err := a.Prepare(t.Context(), "shared"); errs.CodeOf(err) != errs.Busy {
				t.Fatalf("pool not locked during deletion: %v", err)
			}
			if err := os.RemoveAll(filepath.Dir(a.Overlay)); err != nil {
				_ = finish()
				t.Fatal(err)
			}
			if err := finish(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, poolName, result.Object)); !os.IsNotExist(err) {
				t.Fatal("standalone clone retained the old base", err)
			}
			run(t, b, "compare", "-f", "raw", "-F", "qcow2", expected, b.Overlay)
		})
	}
}

func TestCancelDuringSnapshotCommit(t *testing.T) {
	root := t.TempDir()
	v := testVolume(t, filepath.Join(root, "mas_8.avd"), "qcow2")
	expected := seed(t, v, "qcow2", false)
	before, err := regular(v.Overlay)
	if err != nil {
		t.Fatal(err)
	}
	v.CopyBase = copyTestSeed
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	runImage := v.Run
	v.Run = func(c context.Context, d time.Duration, args ...string) ([]byte, []byte, int, error) {
		if args[0] == "check" && strings.HasSuffix(args[len(args)-1], ".tmp") {
			cancel()
			return nil, nil, -1, ctx.Err()
		}
		return runImage(c, d, args...)
	}
	p, err := v.Prepare(ctx, "clone")
	if err != nil {
		t.Fatal(err)
	}
	err = p.Commit(ctx)
	p.Close()
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("late cancel: %v", err)
	}
	if err = unchanged(v.Overlay, before); err != nil {
		t.Fatal(err)
	}
	if after, err := regular(v.Overlay); err != nil || after.Mode() != before.Mode() {
		t.Fatalf("changed writable source: %v %v", after, err)
	}
	if _, err = os.Lstat(filepath.Join(filepath.Dir(v.Overlay), Marker)); !os.IsNotExist(err) {
		t.Fatalf("stale guard: %v", err)
	}
	if items, err := os.ReadDir(filepath.Join(root, poolName)); err != nil || len(items) > 0 {
		t.Fatalf("stale object: %v %v", items, err)
	}
	run(t, v, "compare", "-f", "raw", "-F", "qcow2", expected, v.Overlay)
}
