package components

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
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

func TestLegacyPruneOnlyConfirmedItems(t *testing.T) {
	r := legacyRoot(t)
	image, store := legacyDirs(t, r)
	legacyFile(t, filepath.Join(store, "keep.apk"), 17)
	st, err := Legacy(r)
	if err != nil || len(st.Items) != 1 || st.Items[0].ID != "play-store" {
		t.Fatalf("preview: %+v %v", st, err)
	}
	legacyFile(t, filepath.Join(image, "late.img"), 99)
	for _, ids := range [][]string{nil, {}, {"play-store", "unknown"}, {"play-store", "play-store"}} {
		if _, err := PruneLegacyItems(r, ids); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("accepted invalid IDs %v: %v", ids, err)
		}
	}
	res, err := PruneLegacyItems(r, []string{st.Items[0].ID})
	if err != nil || len(res.Removed) != 1 || res.RemovedBytes != 17 {
		t.Fatalf("confirmed removal: %+v %v", res, err)
	}
	res, err = PruneLegacyItems(r, []string{"play-store"})
	if err != nil || len(res.Removed) != 0 || res.RemovedBytes != 0 {
		t.Fatalf("an absent component must not widen the scope: %+v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(image, "late.img")); err != nil {
		t.Fatalf("removed an item absent from the preview: %v", err)
	}
}

func TestLegacyPruneReportsPartialRemoval(t *testing.T) {
	r := legacyRoot(t)
	image, store := legacyDirs(t, r)
	legacyFile(t, filepath.Join(image, "system.img"), 17)
	legacyFile(t, filepath.Join(store, "old"), 23)
	st, err := Legacy(r)
	if err != nil || len(st.Items) != 2 {
		t.Fatalf("preview: %+v %v", st, err)
	}
	// Swap the second directory after the scan. The first removal should
	// still be reported, but the replacement must not be deleted.
	if err := os.Rename(store, filepath.Join(r.SDK(), "old-store")); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(store, "replacement")
	legacyFile(t, keep, 7)
	dirs := make(map[string]string)
	for _, target := range legacyTargets {
		dirs[target.ID] = target.Dir
	}
	res, err := pruneLegacyScan(r, st.Items, dirs)
	if errs.CodeOf(err) != errs.NotReady || res == nil || len(res.Removed) != 1 || res.Removed[0].ID != "system-image" ||
		res.RemovedBytes != 17 || res.Failed == nil || res.Failed.ID != "play-store" {
		t.Fatalf("partial removal: %+v %v", res, err)
	}
	if d := errs.DetailsOf(err); d[errs.RemovedComponents] != "system-image" || d[errs.FailedComponent] != "play-store" {
		t.Fatalf("details: %+v", d)
	}
	if _, err := os.Stat(image); !os.IsNotExist(err) {
		t.Fatalf("first directory not removed: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyPruneRejectsAChangedDirectory(t *testing.T) {
	r := legacyRoot(t)
	_, store := legacyDirs(t, r)
	legacyFile(t, filepath.Join(store, "old"), 1)
	st, err := Legacy(r)
	if err != nil || len(st.Items) != 1 {
		t.Fatalf("preview: %+v %v", st, err)
	}
	if err := os.Rename(store, filepath.Join(r.SDK(), "old-store")); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(store, "replacement")
	legacyFile(t, keep, 1)
	if removed, err := removeLegacyItem(r, "playstore-next", st.Items[0]); removed || errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("changed directory accepted: %t %v", removed, err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyRefusesRedirectedDirectories(t *testing.T) {
	for _, tc := range []struct{ path, remaining string }{
		{"", "sdk/playstore-next"},
		{"sdk", "playstore-next"},
		{"sdk/system-images/android-37.0", "google_apis/x86_64"},
		{"sdk/playstore-next", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			base := testutil.TempDir(t)
			r := &root.Root{Dir: filepath.Join(base, "install")}
			link := filepath.Join(r.Dir, filepath.FromSlash(tc.path))
			shared := filepath.Join(base, "shared")
			keep := filepath.Join(shared, filepath.FromSlash(tc.remaining), "untouched")
			legacyFile(t, keep, 7)
			if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS == "windows" {
				// Directory junctions do not require developer mode or elevation.
				cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", filepath.Join("install", filepath.FromSlash(tc.path)), "shared")
				cmd.Dir = base
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Skipf("junction unavailable: %v %s", err, out)
				}
			} else if err := os.Symlink(shared, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			target, err := os.Stat(link)
			dest, destErr := os.Stat(shared)
			if err != nil || destErr != nil || !os.SameFile(target, dest) {
				t.Fatalf("invalid redirect fixture: %v %v", err, destErr)
			}
			if st, err := Legacy(r); err == nil || st != nil {
				t.Fatalf("listed a redirected target: %+v %v", st, err)
			}
			if res, err := PruneLegacy(r); err == nil || res != nil {
				t.Fatalf("accepted a redirected target: %+v %v", res, err)
			}
			if data, err := os.ReadFile(keep); err != nil || len(data) != 7 {
				t.Fatalf("the shared fixture changed: %v", err)
			}
		})
	}
}

func TestLegacyPruneRequiresReadableInstanceState(t *testing.T) {
	for _, entry := range []string{"metadata", "config", "image", "avd-home"} {
		t.Run(entry, func(t *testing.T) {
			r := legacyRoot(t)
			_, store := legacyDirs(t, r)
			keep := filepath.Join(store, "keep")
			legacyFile(t, keep, 1)
			switch entry {
			case "metadata":
				putInstance(t, r, 1, "system-images/android-37.0/google_apis/x86_64")
				legacyFile(t, r.MetadataPath(), 1)
			case "config":
				legacyFile(t, filepath.Join(r.AvdHome(), "mas_1.ini"), 1)
				if err := os.MkdirAll(filepath.Join(r.AvdHome(), "mas_1.avd", "config.ini"), 0755); err != nil {
					t.Fatal(err)
				}
			case "image":
				putInstance(t, r, 1, "")
			case "avd-home":
				legacyFile(t, r.AvdHome(), 1)
			}
			if _, err := Legacy(r); err == nil {
				t.Fatal("listed components with uncertain references")
			}
			if _, err := PruneLegacy(r); err == nil {
				t.Fatal("removed components with uncertain references")
			}
			if _, err := os.Stat(keep); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLegacyAdviceDoesNotBypassConfirmation(t *testing.T) {
	r := legacyRoot(t)
	putInstance(t, r, 1, "system-images/android-37.0/google_apis/x86_64")
	_, err := PruneLegacy(r)
	if errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("legacy instance did not block cleanup: %v", err)
	}
	if a := errs.As(err).Advice; !strings.Contains(a, "备份") || !strings.Contains(a, "确认删除") ||
		strings.Contains(a, "--yes") || !strings.Contains(a, "不会删除实例数据盘") {
		t.Fatalf("unsafe advice: %s", a)
	}
}
