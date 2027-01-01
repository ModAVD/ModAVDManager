package sharedisk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPartialDeleteRetry(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "mas_1.avd")
	v := testVolume(t, dir, "qcow2")
	seed(t, v, "qcow2", false)
	v.CopyBase = copyTestSeed
	r := perform(t, v, "clone")
	obj, err := inspect(root, r.Object)
	if err != nil {
		t.Fatal(err)
	}
	finish, err := GuardRemoval(root, dir)
	if err != nil || finish == nil {
		t.Fatal(err)
	}
	for _, f := range []string{v.Local, v.Overlay, filepath.Join(dir, Marker)} {
		if err = os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	if err = finish(); err != nil {
		t.Fatal(err)
	}
	retry, err := GuardRemoval(root, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if retry != nil {
		if err = retry(); err != nil {
			t.Fatal(err)
		}
	}
	refs, err := references(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(obj.path(objectImage)); !os.IsNotExist(err) {
		t.Errorf("retained object after retry: guardOnRetry=%v refs=%v err=%v", retry != nil, refs, err)
	}
}

func TestRenamedCopySurvivesDetachAndDelete(t *testing.T) {
	parent := t.TempDir()
	src := filepath.Join(parent, "mas_0.avd")
	dst := filepath.Join(parent, "mas_1.avd")
	a := testVolume(t, src, "raw")
	b := testVolume(t, dst, "raw")
	expected := seed(t, a, "raw", false)
	a.CopyBase = copyTestSeed
	p, err := a.Prepare(t.Context(), "clone")
	mustSwap(t, err)
	func() {
		defer p.Close()
		mustSwap(t, copyTestSeed(t.Context(), p.Image(), b.Overlay))
		mustSwap(t, p.RegisterCopy(t.Context(), dst))
		mustSwap(t, p.Commit(t.Context()))
	}()
	backup := dst + ".bak"
	mustSwap(t, os.Rename(dst, backup))
	perform(t, a, "detach")
	if _, err := inspect(parent, p.Result.Object); err != nil {
		t.Fatal("detach lost the renamed copy's base", err)
	}

	// The layer alone must protect the object during a later sweep.
	mustSwap(t, os.Remove(filepath.Join(backup, Marker)))
	finish, err := GuardRemoval(parent, src)
	mustSwap(t, err)
	if finish == nil {
		t.Fatal("missing deletion guard")
	}
	err = os.RemoveAll(src)
	mustSwap(t, finish())
	mustSwap(t, err)
	mustSwap(t, os.Rename(backup, dst))
	if id, err := Current(b.Overlay); err != nil || id != p.Result.Object {
		t.Fatalf("lost markerless copy: %q %v", id, err)
	}
	run(t, b, "compare", "-f", "raw", "-F", "qcow2", expected, b.Overlay)
}

func TestSweepRenamedRecordsAndRetry(t *testing.T) {
	parent := t.TempDir()
	lock, err := poolLock(parent)
	mustSwap(t, err)
	defer lock.Unlock()
	id := digest(nil)
	backup := filepath.Join(parent, "backup")
	pending := stageFile(t, backup, swapName)
	mustSwap(t, mark(backup, id))
	unrelated := stageFile(t, filepath.Join(parent, "notes"), "readme")
	stage := stageFile(t, filepath.Join(parent, poolName, ".build-1"), objectMeta)
	if err := sweep(parent); err == nil {
		t.Fatal("swept with a pending swap in a renamed directory")
	}
	if _, err := os.Stat(stage); err != nil {
		t.Fatal(err)
	}
	mustSwap(t, os.Remove(pending))
	refs, err := references(parent)
	if err != nil || refs[id] != 1 {
		t.Fatalf("lost marker without a layer: %v %v", refs, err)
	}
	mustSwap(t, sweep(parent))
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("retained stale stage after retry", err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal(err)
	}
}

func TestStaleSharedStage(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "mas_1.avd")
	v := testVolume(t, dir, "qcow2")
	seed(t, v, "qcow2", false)
	v.CopyBase = copyTestSeed
	p, err := v.Prepare(t.Context(), "clone")
	if err != nil {
		t.Fatal(err)
	}
	path, stage := p.pending.dir, p.stage
	p.lock.Unlock() // No deferred cleanup in a killed writer.
	perform(t, v, "clone")
	perform(t, v, "share")
	stale := stageFile(t, filepath.Join(root, poolName, ".build-1"), objectMeta)
	for _, action := range []string{"shared", "verify-shared"} {
		perform(t, v, action)
		if _, err := os.Stat(stale); err != nil {
			t.Fatalf("%s swept an unrelated stage: %v", action, err)
		}
	}
	perform(t, v, "detach")
	for _, f := range []string{path, stage, stale} {
		if _, err = os.Lstat(f); !os.IsNotExist(err) {
			t.Errorf("retained %v after clone/share/verify/detach, err=%v", filepath.Base(f), err)
		}
	}
}

func stageFile(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSweepStageOwnership(t *testing.T) {
	parent := t.TempDir()
	pool := filepath.Join(parent, poolName)
	build := filepath.Join(pool, ".build-1")
	drop := filepath.Join(pool, ".drop-2", digest([]byte("partial")))
	other := filepath.Join(pool, ".drop-3")
	tmp := ".modavd-share-4.tmp"
	keep := []string{
		stageFile(t, build, objectMeta), stageFile(t, build, "extra"),
		stageFile(t, drop, objectImage), stageFile(t, drop, "extra"),
		stageFile(t, other, "extra"), stageFile(t, filepath.Join(other, digest(nil)), objectIndex),
		stageFile(t, filepath.Join(parent, "foreign.avd"), tmp),
		stageFile(t, filepath.Join(parent, "mas_0.avd"), ".modavd-share-04.tmp"),
	}
	gone := filepath.Join(pool, ".drop-5")
	stageFile(t, filepath.Join(gone, digest([]byte("unreferenced"))), objectMeta)
	layer := stageFile(t, filepath.Join(parent, "mas_0.avd"), tmp)
	lock, err := poolLock(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	if err = sweep(parent); err == nil {
		t.Fatal("unknown members did not cause a warning")
	}
	for _, path := range keep {
		if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
			t.Errorf("changed %s: %q, %v", path, data, err)
		}
	}
	for _, path := range []string{gone, layer} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("retained %s: %v", path, err)
		}
	}
}

func TestSweepUnregisteredLayerAndIndexes(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "foreign.avd")
	v := testVolume(t, dir, "qcow2")
	seed(t, v, "qcow2", false)
	v.CopyBase = copyTestSeed
	r := perform(t, v, "clone")
	if err := os.Remove(filepath.Join(dir, Marker)); err != nil {
		t.Fatal(err)
	}
	lock, err := poolLock(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	obj, err := inspect(parent, r.Object)
	if err != nil {
		t.Fatal(err)
	}
	stage := obj.path(".index-1")
	index := stageFile(t, stage, objectIndex)
	extra := stageFile(t, stage, "userdata.img")
	if err = sweep(parent); err == nil {
		t.Fatal("accepted a disk in an index stage")
	}
	for _, path := range []string{index, extra, obj.path(objectImage)} {
		if _, err = regular(path); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err = sweep(parent); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(stage); !os.IsNotExist(err) {
		t.Fatal("retained stale index", err)
	}
	if got, err := Current(v.Overlay); err != nil || got != r.Object {
		t.Fatalf("lost unregistered layer: %q %v", got, err)
	}
	if err = os.Remove(v.Overlay); err != nil {
		t.Fatal(err)
	}
	// Even a known seed name is foreign when the manifest names another.
	extra = stageFile(t, obj.dir, "userdata.img")
	if err = collect(parent, obj.ID); err == nil {
		t.Fatal("collected an object with unknown members")
	}
	if _, err = inspect(parent, obj.ID); err != nil {
		t.Fatal("object moved or damaged", err)
	}
	if err = os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err = sweep(parent); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(obj.dir); !os.IsNotExist(err) {
		t.Fatal("retained unreferenced object", err)
	}
}

func TestChooseSkipsOnlyUnrelatedFailures(t *testing.T) {
	parent := t.TempDir()
	v := testVolume(t, filepath.Join(parent, "mas_0.avd"), "qcow2")
	seed(t, v, "qcow2", false)
	v.CopyBase = copyTestSeed
	r := perform(t, v, "clone")
	lock, err := poolLock(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	x := &index{id: digest(nil), size: r.VirtualBytes, count: 70}
	warnings := 0
	v.Warn = func(error) { warnings++ }
	bad := v
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	bad.Run = func(c context.Context, _ time.Duration, _ ...string) ([]byte, []byte, int, error) {
		if c == ctx {
			cancel()
		}
		return nil, nil, -1, errors.New("check failed")
	}
	if _, _, err = bad.choose(ctx, x); !errors.Is(err, context.Canceled) || warnings != 0 {
		t.Fatal("ignored cancellation", err, warnings)
	}
	if obj, _, err := bad.choose(t.Context(), x); err != nil || obj.ID != "" || warnings != 1 {
		t.Fatal("unreadable candidate", err, obj.ID, warnings)
	}
	obj, err := inspect(parent, r.Object)
	if err != nil {
		t.Fatal(err)
	}
	obj, err = v.ensureIndex(t.Context(), obj)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(obj.path(objectIndex), make([]byte, obj.indexSize()), 0600); err != nil {
		t.Fatal(err)
	}
	if got, _, err := v.choose(t.Context(), x); err != nil || got.ID != "" || warnings != 2 {
		t.Fatal("corrupt candidate", err, got.ID, warnings)
	}
	x.id = obj.checksum()
	if _, _, err = v.choose(t.Context(), x); err == nil || warnings != 2 {
		t.Fatal("ignored corrupt exact match", err, warnings)
	}
}
