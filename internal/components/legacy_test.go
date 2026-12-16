package components

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// legacyRoot is a ModAVD root under a temporary directory (no emulator needed:
// Legacy only reads sdk\ and avd\).
func legacyRoot(t *testing.T) *root.Root {
	t.Helper()
	dir := testutil.TempDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "sdk"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func legacyFile(t *testing.T, p string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

// putInstance writes mas_<i>.ini, its config.ini with the given image and the
// metadata entry of the next engine, as avd.List reads them.
func putInstance(t *testing.T, r *root.Root, i int, image string) {
	t.Helper()
	dir := filepath.Join(r.AvdHome(), root.AvdName(i)+".avd")
	legacyFile(t, filepath.Join(r.AvdHome(), root.AvdName(i)+".ini"), 1)
	legacyFile(t, filepath.Join(dir, "config.ini"), 1)
	cfg := filepath.Join(dir, "config.ini")
	if err := os.WriteFile(cfg, []byte("image.sysdir.1="+image+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	meta := `{"instances":{"` + strconv.Itoa(i) + `":{"engine":"next"}}}`
	if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
}

func legacyDirs(t *testing.T, r *root.Root) (image, store string) {
	return filepath.Join(r.SDK(), "system-images", "android-37.0", "google_apis", "x86_64"),
		filepath.Join(r.SDK(), "playstore-next")
}

func TestLegacyListsAndPrunesOnlyTheTwoLeftovers(t *testing.T) {
	r := legacyRoot(t)
	image, store := legacyDirs(t, r)
	legacyFile(t, filepath.Join(image, "system.img"), 1000)
	legacyFile(t, filepath.Join(image, "kernel-ranchu"), 100)
	legacyFile(t, filepath.Join(store, "Phonesky.apk"), 300)
	keep := filepath.Join(r.SDK(), "platform-tools", "adb.exe")
	legacyFile(t, keep, 10)
	download := filepath.Join(r.Dir, "downloads", "kept.zip")
	legacyFile(t, download, 20)

	st, err := Legacy(r)
	if err != nil {
		t.Fatal(err)
	}
	if st.Blocked || len(st.Instances) != 0 {
		t.Fatalf("nothing uses the old image, blocked=%v instances=%v", st.Blocked, st.Instances)
	}
	if len(st.Items) != 2 || st.Bytes != 1400 {
		t.Fatalf("items=%+v bytes=%d, want the two leftovers and 1400", st.Items, st.Bytes)
	}
	for _, want := range []string{"system-image", "play-store"} {
		found := false
		for _, it := range st.Items {
			found = found || it.ID == want
		}
		if !found {
			t.Errorf("no %s item in %+v", want, st.Items)
		}
	}

	res, err := PruneLegacy(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 2 || res.RemovedBytes != 1400 {
		t.Fatalf("removed=%+v bytes=%d, want the two leftovers and 1400", res.Removed, res.RemovedBytes)
	}
	for _, gone := range []string{image, store} {
		if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there (err %v)", gone, err)
		}
	}
	for _, kept := range []string{keep, download} {
		if _, err := os.Lstat(kept); err != nil {
			t.Errorf("%s was deleted too: %v", kept, err)
		}
	}
	again, err := Legacy(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Items) != 0 || again.Bytes != 0 {
		t.Fatalf("after pruning: %+v", again)
	}
}

func TestLegacyNothingToClean(t *testing.T) {
	r := legacyRoot(t)
	st, err := Legacy(r)
	if err != nil {
		t.Fatal(err)
	}
	if st.Blocked || len(st.Items) != 0 || st.Bytes != 0 {
		t.Fatalf("an empty root: %+v", st)
	}
	res, err := PruneLegacy(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 0 || res.RemovedBytes != 0 {
		t.Fatalf("an empty root pruned: %+v", res)
	}
}

func TestLegacyNotListedWhileAnInstanceUsesTheDebugImage(t *testing.T) {
	r := legacyRoot(t)
	image, store := legacyDirs(t, r)
	legacyFile(t, filepath.Join(image, "system.img"), 1000)
	legacyFile(t, filepath.Join(store, "Phonesky.apk"), 300)
	putInstance(t, r, 0, `system-images\android-37.0\google_apis\x86_64`)

	st, err := Legacy(r)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Blocked || len(st.Instances) != 1 || st.Instances[0] != 0 {
		t.Fatalf("the instance on the debug image did not block: %+v", st)
	}
	if len(st.Items) != 0 || st.Bytes != 0 {
		t.Fatalf("blocked but listed: %+v", st)
	}
	if _, err := PruneLegacy(r); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("pruning with the instance still there: %v", err)
	}
	for _, still := range []string{image, store} {
		if _, err := os.Lstat(still); err != nil {
			t.Errorf("%s was deleted while an instance uses it: %v", still, err)
		}
	}
}

func TestLegacyListedAgainWithOnlyPlayImageInstances(t *testing.T) {
	r := legacyRoot(t)
	image, _ := legacyDirs(t, r)
	legacyFile(t, filepath.Join(image, "system.img"), 10)
	putInstance(t, r, 0, `system-images\android-37.0\google_apis_playstore\x86_64`)

	st, err := Legacy(r)
	if err != nil {
		t.Fatal(err)
	}
	if st.Blocked || len(st.Items) != 1 {
		t.Fatalf("a Play image instance must not block the cleanup: %+v", st)
	}
}

func TestLegacyPathOutsideSDKIsRefused(t *testing.T) {
	r := legacyRoot(t)
	outside := filepath.Join(r.Dir, "outside")
	legacyFile(t, filepath.Join(outside, "keep.txt"), 1)

	old := legacyTargets
	legacyTargets = []legacyTarget{{ID: "x", Name: "x", Dir: filepath.Join("..", "outside")}}
	t.Cleanup(func() { legacyTargets = old })

	if _, err := Legacy(r); errs.CodeOf(err) != errs.Internal {
		t.Fatalf("an escaping path was not refused: %v", err)
	}
	if _, err := PruneLegacy(r); errs.CodeOf(err) != errs.Internal {
		t.Fatalf("an escaping path was not refused by prune: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Fatalf("a file outside sdk was deleted: %v", err)
	}
}
