package avd

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/root"
)

func storageOptions(r *root.Root, parent string) CreateOptions {
	return CreateOptions{Engine: engine.Next, MemoryMB: 4096, CPU: 2, DataPartitionGB: 16, FPS: 60, StorageDir: parent,
		RegisterStorage: func(i int, dir string) (func() error, error) {
			return func() error { return r.RollbackStorage(i, dir) }, r.RegisterStorage(i, dir)
		},
	}
}

func TestExternalStorageCreateRollback(t *testing.T) {
	r := nextRoot(t)
	parent := t.TempDir()
	opt := storageOptions(r, parent)
	register := opt.RegisterStorage
	opt.RegisterStorage = nil
	if _, err := Create(r, 1, opt); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("created without a registration handler: %v", err)
	}
	rolledBack := false
	opt.RegisterStorage = func(i int, dir string) (func() error, error) {
		undo, err := register(i, dir)
		if err != nil {
			t.Fatal(err)
		}
		// Fail the first config write after ownership was recorded.
		if err := os.Mkdir(filepath.Join(dir, "config.ini"), 0700); err != nil {
			t.Fatal(err)
		}
		return func() error {
			rolledBack = true
			return undo()
		}, nil
	}
	if _, err := Create(r, 1, opt); err == nil || !rolledBack {
		t.Fatalf("failed creation did not use its rollback: %v", err)
	}
	for _, path := range []string{filepath.Join(parent, "mas_1.avd"), r.StorageRecord(1), IniPath(r, 1)} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("leftover registration or data: %s (%v)", path, err)
		}
	}
}

func TestExternalStorageLifecycle(t *testing.T) {
	r := nextRoot(t)
	parent := filepath.Join(t.TempDir(), "游戏 data")
	if err := os.Mkdir(parent, 0755); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(parent, "keep.txt")
	writeFile(t, sibling, []byte("keep"))
	in, err := Create(r, 1, storageOptions(r, parent))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "mas_1.avd")
	if in.Dir != dir || Dir(r, 1) != dir || filepath.Dir(ConfigPath(r, 1)) != dir {
		t.Fatal(in.Dir)
	}
	reg, err := ReadIni(IniPath(r, 1))
	if err != nil || reg.Value("path") != dir || reg.Value("path.rel") != "" {
		t.Fatalf("registration: %v %v", reg, err)
	}
	if moved, err := RepairMovedRegistration(r, 1); err != nil || moved {
		t.Fatalf("unexpected repair: %v %v", moved, err)
	}
	if _, err := Create(r, 1, storageOptions(r, "")); err == nil {
		t.Fatal("reused occupied slot")
	}
	second, err := Create(r, 2, storageOptions(r, parent))
	if err != nil {
		t.Fatal(err)
	}
	if err := Delete(r, 1, nil); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("removed external files without a cleanup handler: %v", err)
	}
	if err := Delete(r, 1, &StorageRemoval{External: r.RemoveStorage}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, IniPath(r, 1), r.StorageRecord(1)} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("left behind %s: %v", p, err)
		}
	}
	for _, p := range []string{sibling, second.Dir} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Create(r, 1, storageOptions(r, "")); err != nil {
		t.Fatal(err)
	}
	if Dir(r, 1) != r.DefaultInstanceDir(1) {
		t.Fatal("storage leaked across slot reuse")
	}
}

func TestExternalStorageOfflineAndReplaced(t *testing.T) {
	r := nextRoot(t)
	parent := t.TempDir()
	in, err := Create(r, 1, storageOptions(r, parent))
	if err != nil {
		t.Fatal(err)
	}
	saved := in.Dir + ".away"
	if err := os.Rename(in.Dir, saved); err != nil {
		t.Fatal(err)
	}
	refuse := func() {
		t.Helper()
		if _, err := Get(r, 1); err == nil {
			t.Fatal("opened a missing or substituted directory")
		}
		list, err := List(r)
		if err != nil || len(list) != 1 || !list[0].StorageUnavailable {
			t.Fatalf("lost reserved slot: %+v %v", list, err)
		}
		if _, err := Create(r, 1, storageOptions(r, "")); err == nil {
			t.Fatal("reused offline slot")
		}
		if err := Delete(r, 1, &StorageRemoval{External: r.RemoveStorage}); err == nil {
			t.Fatal("deleted unverified directory")
		}
		if _, err := os.Stat(IniPath(r, 1)); err != nil {
			t.Fatal(err)
		}
	}
	refuse()
	if err := os.Mkdir(in.Dir, 0755); err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(filepath.Join(saved, root.StorageOwner))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(in.Dir, root.StorageOwner), marker)
	writeFile(t, filepath.Join(in.Dir, "keep.txt"), []byte("keep"))
	refuse()
	if _, err := os.Stat(filepath.Join(in.Dir, "keep.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(in.Dir, in.Dir+".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(saved, in.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Get(r, 1); err != nil {
		t.Fatal(err)
	}
	reg, err := ReadIni(IniPath(r, 1))
	if err != nil {
		t.Fatal(err)
	}
	reg.Set("path", in.Dir+".other")
	if err := WriteIni(IniPath(r, 1), reg); err != nil {
		t.Fatal(err)
	}
	if _, err := RepairMovedRegistration(r, 1); err == nil {
		t.Fatal("accepted redirected INI")
	}
	if err := Delete(r, 1, &StorageRemoval{External: r.RemoveStorage}); err == nil {
		t.Fatal("deleted with conflicting registration")
	}
}

func TestExternalStorageLostRecord(t *testing.T) {
	r := nextRoot(t)
	in, err := Create(r, 1, storageOptions(r, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.StorageRecord(1)); err != nil {
		t.Fatal(err)
	}
	local := r.DefaultInstanceDir(1)
	if err := os.Mkdir(local, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(local, "config.ini"), []byte("keep=true"))
	if _, err := Get(r, 1); err == nil {
		t.Fatal("lost record allowed a local fallback")
	}
	if err := Delete(r, 1, &StorageRemoval{External: r.RemoveStorage}); err == nil {
		t.Fatal("deleted with missing record")
	}
	for _, dir := range []string{local, in.Dir} {
		if _, err := os.Stat(filepath.Join(dir, "config.ini")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExternalStorageRefusesUnsafeParent(t *testing.T) {
	r := nextRoot(t)
	parent := t.TempDir()
	existing := filepath.Join(parent, "mas_1.avd")
	if err := os.Mkdir(existing, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(existing, "keep"), []byte("data"))
	for _, p := range []string{"relative", r.Dir, r.SDK(), existing, parent, filepath.Join(parent, "missing"), `\\server\share`, parent + "\npath=x"} {
		if _, err := Create(r, 1, storageOptions(r, p)); err == nil {
			t.Errorf("accepted %q", p)
		}
	}
	if _, err := os.Stat(filepath.Join(existing, "keep")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.StorageRecord(1)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected record")
	}
}

func TestExternalStorageOtherBundle(t *testing.T) {
	r := nextRoot(t)
	other := nextRoot(t)
	nested := filepath.Join(other.AvdHome(), "nested")
	if err := os.MkdirAll(nested, 0755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{other.Dir, other.AvdHome(), nested, other.SDK()} {
		if _, err := r.StorageParent(p); err == nil {
			t.Errorf("accepted another bundle: %s", p)
		}
	}
	if _, err := Create(r, 1, storageOptions(r, other.AvdHome())); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("created inside another bundle: %v", err)
	}
	for _, name := range []string{root.MetadataFile, root.ManifestFile, "ModAVD.exe"} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, name), nil)
		if _, err := r.StorageParent(dir); err == nil {
			t.Errorf("ignored bundle marker %s", name)
		}
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, root.SDKDir), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.StorageParent(dir); err != nil {
		t.Fatalf("an unrelated SDK alone is not a bundle: %v", err)
	}
}

// A previously registered external instance can look like a partial local
// one to the bundle whose avd directory was selected as the storage parent.
func TestExternalStorageOwnerBlocksLocalDelete(t *testing.T) {
	for _, kind := range []string{"file", "broken-link"} {
		t.Run(kind, func(t *testing.T) {
			r := nextRoot(t)
			dir := r.DefaultInstanceDir(1)
			keep := filepath.Join(dir, "userdata.img")
			writeFile(t, keep, []byte("keep"))
			marker := filepath.Join(dir, root.StorageOwner)
			if kind == "file" {
				writeFile(t, marker, []byte("foreign"))
			} else if err := os.Symlink(filepath.Join(dir, "missing"), marker); err != nil {
				t.Skipf("cannot create symlink: %v", err)
			}
			for range 2 {
				if err := Delete(r, 1, nil); errs.CodeOf(err) != errs.NotReady {
					t.Fatalf("deleted a foreign directory: %v", err)
				}
				if _, err := os.Lstat(marker); err != nil || string(readFile(t, keep)) != "keep" {
					t.Fatalf("changed foreign data: %v", err)
				}
			}
		})
	}
}

func TestExternalStorageMovedRoot(t *testing.T) {
	r := nextRoot(t)
	in, err := Create(r, 1, storageOptions(r, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(r.Dir, moved); err != nil {
		t.Fatal(err)
	}
	other, err := root.New(moved)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		_, err := Get(other, 1)
		if errs.CodeOf(err) != errs.NotReady || errs.DetailsOf(err)[errs.Reason] != want {
			t.Fatalf("access: %v (%v), want reason %q", err, errs.DetailsOf(err), want)
		}
		if err := Delete(other, 1, &StorageRemoval{External: other.RemoveStorage}); errs.CodeOf(err) != errs.NotReady || errs.DetailsOf(err)[errs.Reason] != want {
			t.Fatalf("delete: %v (%v), want reason %q", err, errs.DetailsOf(err), want)
		}
		list, err := List(other)
		if err != nil || len(list) != 1 || !list[0].StorageUnavailable || list[0].StorageRootMoved != (want == "storage_root_moved") {
			t.Fatalf("list: %+v (%v), want reason %q", list, err, want)
		}
	}
	check("storage_root_moved")
	if err := os.Rename(in.Dir, in.Dir+".away"); err != nil {
		t.Fatal(err)
	}
	check("")
	if err := os.Rename(in.Dir+".away", in.Dir); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(in.Dir, root.StorageOwner)
	owner := readFile(t, marker)
	writeFile(t, marker, []byte("mismatch"))
	check("")
	writeFile(t, marker, owner)
	if err := os.Rename(moved, r.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Get(r, 1); err != nil {
		t.Fatal(err)
	}
}

func TestExternalStorageRootJunction(t *testing.T) {
	r := nextRoot(t)
	if _, err := Create(r, 1, storageOptions(r, t.TempDir())); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "bundle")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, r.Dir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	t.Cleanup(func() { os.Remove(link) })
	alias, err := root.New(link)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Get(alias, 1); errs.DetailsOf(err)[errs.Reason] != "storage_root_moved" {
		t.Fatalf("junction access: %v (%v)", err, errs.DetailsOf(err))
	}
	if _, err := Get(r, 1); err != nil {
		t.Fatalf("lost original registration: %v", err)
	}
}

// An interrupted copy can leave only the storage record. Reading that slot
// alone must report it as unavailable, exactly as the whole list does.
func TestExternalStorageRecordOnly(t *testing.T) {
	r := nextRoot(t)
	in, err := Create(r, 1, storageOptions(r, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Create(r, 2, storageOptions(r, "")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(IniPath(r, 1)); err != nil {
		t.Fatal(err)
	}
	// While the directory is reachable this is not a bootable instance.
	_, err = Get(r, 1)
	wantCode(t, err, errs.NotFound)
	if err := os.Rename(in.Dir, in.Dir+".away"); err != nil {
		t.Fatal(err)
	}
	_, err = Get(r, 1)
	wantCode(t, err, errs.NotReady)
	list, err := List(r)
	if err != nil || len(list) != 2 || !list[0].StorageUnavailable || list[1].StorageUnavailable {
		t.Fatalf("list: %+v %v", list, err)
	}
	if other, err := Get(r, 2); err != nil || other.Index != 2 || other.StorageUnavailable {
		t.Fatalf("other slot: %+v %v", other, err)
	}
	_, err = Get(r, 3)
	wantCode(t, err, errs.NotFound)
}
