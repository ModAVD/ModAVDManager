package avd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
)

func storageOptions(r *root.Root, parent string) CreateOptions {
	return CreateOptions{Engine: engine.Next, MemoryMB: 4096, CPU: 2, DataPartitionGB: 16, FPS: 60, StorageDir: parent,
		RegisterStorage: func(i int, dir string) (func() error, error) {
			return func() error { return r.RemoveStorage(i, dir) }, r.RegisterStorage(i, dir)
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
	if err := Delete(r, 1, r.RemoveStorage); err != nil {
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
		if err := Delete(r, 1, r.RemoveStorage); err == nil {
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
	if err := Delete(r, 1, r.RemoveStorage); err == nil {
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
	if err := Delete(r, 1, r.RemoveStorage); err == nil {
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
