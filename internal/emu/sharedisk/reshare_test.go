package sharedisk

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReshareAfterLayerUpdate(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	makeInst := func(name string) Volume {
		v := testVolume(t, filepath.Join(root, name+".avd"), "raw")
		v.CopyBase = copyTestSeed
		return v
	}
	a, b, c, d := makeInst("mas_1"), makeInst("mas_2"), makeInst("mas_3"), makeInst("mas_4")
	clone := func(from, to Volume) string {
		p, e := from.Prepare(ctx, "clone")
		must(e)
		defer p.Close()
		must(copyTestSeed(ctx, p.Image(), to.Overlay))
		must(p.RegisterCopy(ctx, filepath.Dir(to.Overlay)))
		must(p.Commit(ctx))
		return p.Result.Object
	}
	v1 := seed(t, a, "raw", false)
	old := clone(a, b)
	first := perform(t, a, "verify-shared")
	if !first.IndexCreated || first.Verified {
		t.Fatalf("expected baseline: %+v", first)
	}
	if !perform(t, b, "verify-shared").Verified {
		t.Fatal("baseline not checked")
	}
	version2 := makeInst("fixture")
	v2 := seed(t, version2, "raw", true)
	tmp := a.Overlay + ".new"
	run(t, a, "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", version2.Overlay, tmp)
	run(t, a, "rebase", "-f", "qcow2", "-F", "qcow2", "-b", filepath.Join(root, poolName, old, objectImage), tmp)
	run(t, a, "rebase", "-u", "-f", "qcow2", "-F", "qcow2", "-b", backing(old), tmp)
	must(os.Rename(tmp, a.Overlay))
	check := func(v Volume, raw string) { run(t, v, "compare", "-f", "raw", "-F", "qcow2", raw, v.Overlay) }
	check(a, v2)
	check(b, v1)
	if r := perform(t, a, "share"); r.Object != old || r.NewObject {
		t.Fatal("share replaced base")
	}
	if clone(a, c) != old {
		t.Fatal("copy after update changed base")
	}
	check(c, v2)
	check(b, v1)
	perform(t, a, "detach")
	check(a, v2)
	check(b, v1)
	check(c, v2)
	fresh := clone(a, d)
	if fresh == old {
		t.Fatal("unexpected base reuse")
	}
	check(a, v2)
	check(b, v1)
	check(c, v2)
	check(d, v2)

	// Remove the source first. Its newly cloned overlay must keep the new
	// base alive independently of the older pair of copies.
	finish, err := GuardRemoval(root, filepath.Dir(a.Overlay))
	must(err)
	if finish == nil {
		t.Fatal("no deletion guard for shared source")
	}
	removeErr := os.RemoveAll(filepath.Dir(a.Overlay))
	cleanupErr := finish()
	must(removeErr)
	must(cleanupErr)
	if id, err := Current(d.Overlay); err != nil || id != fresh {
		t.Fatalf("remaining clone lost base %q: %q, %v", fresh, id, err)
	}
	check(d, v2)
	perform(t, d, "detach")
	check(d, v2)
	if _, err := os.Stat(filepath.Join(root, poolName, fresh)); !os.IsNotExist(err) {
		t.Fatal("last clone did not release base", err)
	}
	check(b, v1)
	check(c, v2)
}
