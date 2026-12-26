package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestExternalStorageSpace(t *testing.T) {
	m, _ := opsTestManager(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "mas_1.avd")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	in := &avd.Instance{Index: 1, Dir: dir}
	spec, _ := engine.For(engine.Next)
	saved := hostDiskFree
	t.Cleanup(func() { hostDiskFree = saved })
	for _, tc := range []struct {
		name string
		free uint64
		err  error
		want bool
	}{
		{"enough", 8 << 30, nil, true},
		{"low", 8<<30 - 1, nil, false},
		{"unreadable", 0, os.ErrPermission, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hostDiskFree = func(path string) (uint64, error) {
				switch path {
				case dir, parent:
					return tc.free, tc.err
				default:
					return 1 << 30, nil
				}
			}
			if it := m.diskItemNow(); it.OK == nil || *it.OK {
				t.Fatal("default disk must remain blocked")
			}
			if err := m.CreateSpaceError(parent); (err == nil) != tc.want || err != nil && errs.CodeOf(err) != errs.PrecheckFailed {
				t.Fatalf("create: %v", err)
			}
			if it := m.launchDiskItem(in, spec); it.OK == nil || *it.OK != tc.want || !it.Blocking {
				t.Fatalf("launch: %+v", it)
			}
		})
	}
}

func TestExternalStorageDiskProbeDiagnostics(t *testing.T) {
	m, warnings := opsTestManager(t)
	parent := t.TempDir()
	in := &avd.Instance{Index: 1, Dir: filepath.Join(parent, "mas_1.avd")}
	if err := os.Mkdir(in.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	const raw = "private disk probe error"
	saved := hostDiskFree
	t.Cleanup(func() { hostDiskFree = saved })
	hostDiskFree = func(string) (uint64, error) { return 0, errors.New(raw) }
	var logs []string
	m.Log = m.Log.Tee(func(_ logx.Level, msg string) { logs = append(logs, msg) })
	checkLog := func(dir string) {
		t.Helper()
		if len(logs) != 1 || !strings.Contains(logs[0], raw) || !strings.Contains(logs[0], dir) {
			t.Fatalf("disk diagnostics for %s: %v", dir, logs)
		}
		logs = nil
	}
	if err := m.CreateSpaceError(parent); errs.CodeOf(err) != errs.PrecheckFailed || strings.Contains(err.Error(), raw) {
		t.Fatalf("external create: %v", err)
	}
	checkLog(parent)
	spec, _ := engine.For(engine.Next)
	if it := m.launchDiskItem(in, spec); it.OK == nil || *it.OK || strings.Contains(it.Reason+it.Advice, raw) {
		t.Fatalf("external launch: %+v", it)
	}
	checkLog(in.Dir)
	if err := m.CreateSpaceError(""); err != nil {
		t.Fatalf("default create: %v", err)
	}
	checkLog(m.Root.Dir)
	if it := m.diskItemNow(); it.OK != nil || strings.Contains(it.Reason+it.Advice, raw) {
		t.Fatalf("default disk: %+v", it)
	}
	checkLog(m.Root.Dir)
	if messages := warnings.Messages(); len(messages) != 0 {
		t.Fatalf("unexpected user-facing warnings: %v", messages)
	}
}

func TestExternalStorageClone(t *testing.T) {
	m, fake, i, src, imageDir := nextCloneSetup(t)
	parent := t.TempDir()
	base := filepath.Join(imageDir, "encryptionkey.img")
	writeTestFile(t, base, "raw")
	rel, err := filepath.Rel(src, base)
	if err != nil {
		t.Fatal(err)
	}
	const key = "encryptionkey.img.qcow2"
	fake.backing[key] = rel
	writeTestFile(t, filepath.Join(src, key), "key overlay")
	writeTestFile(t, filepath.Join(src, root.StorageOwner), "do not copy")
	res, err := m.Clone(context.Background(), i, CloneRequest{StorageDir: parent})
	if err != nil {
		t.Fatal(err)
	}
	dst := res.Instance
	if filepath.Dir(dst.Path) != parent || dst.Path != avd.Dir(m.Root, dst.Index) {
		t.Fatalf("wrong destination: %s", dst.Path)
	}
	if calls := fake.ran("rebase"); len(calls) != 1 {
		t.Fatalf("relative key backing was not updated for the new parent: %v", calls)
	}
	reg, err := avd.ReadIni(avd.IniPath(m.Root, dst.Index))
	if err != nil || reg.Value("path") != dst.Path || reg.Value("path.rel") != "" {
		t.Fatalf("bad registration: %v %v", reg, err)
	}
	if _, err := m.instance(i); err != nil {
		t.Fatal(err)
	}
}

func TestExternalStorageCancelClone(t *testing.T) {
	m, _, i, _, _ := nextCloneSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	parent := t.TempDir()
	dst, err := m.FreeIndex()
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Clone(ctx, i, CloneRequest{StorageDir: parent, Progress: func(p Progress) {
		if p.Done == 1000 {
			cancel()
		}
	}})
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("cancel: %v", err)
	}
	if files, err := os.ReadDir(parent); err != nil || len(files) != 0 {
		t.Fatalf("leftover files: %v %v", files, err)
	}
	for _, file := range []string{avd.IniPath(m.Root, dst), m.Root.StorageRecord(dst)} {
		if _, err := os.Lstat(file); !os.IsNotExist(err) {
			t.Fatalf("leftover registration: %s", file)
		}
	}
	if _, err := m.instance(i); err != nil {
		t.Fatal(err)
	}
}

// A terminal holding the directory itself used to strand a slot after its
// ownership marker was removed. A retry must finish only that exact delete.
func TestExternalStorageDeleteRetry(t *testing.T) {
	m, _, src, _, _ := nextCloneSetup(t)
	parent := t.TempDir()
	copy, err := m.Clone(t.Context(), src, CloneRequest{StorageDir: parent})
	if err != nil {
		t.Fatal(err)
	}
	dir, i := copy.Instance.Path, copy.Instance.Index
	// Import staging is always under the bundle. Even a matching marker in
	// the user-selected parent does not give us permission to clean siblings.
	stage := filepath.Join(parent, ".modavd-import-"+filepath.Base(dir))
	writeTestFile(t, filepath.Join(stage, ".modavd-import-owner-v1"), filepath.Base(dir))
	writeTestFile(t, filepath.Join(stage, "userdata.img"), "unrelated")
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Delete(t.Context(), i)
	windows.CloseHandle(h)
	if err == nil {
		t.Fatal("deleted a directory held without delete sharing")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("expected failure on final directory removal: %v %v", files, err)
	}
	if _, err := m.instance(i); err == nil {
		t.Fatal("opened a finalizing directory")
	}
	if next, err := m.nextArchiveIndex(); err != nil || next == i {
		t.Fatalf("archive slot %d after failed delete: %v", next, err)
	}
	added := filepath.Join(dir, "keep")
	writeTestFile(t, added, "new")
	if _, err := m.Delete(t.Context(), i); err == nil {
		t.Fatal("deleted a file added after finalization")
	}
	if err := os.Remove(added); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Delete(t.Context(), i); err == nil {
		t.Fatal("removed a replacement directory")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".away", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Delete(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, avd.IniPath(m.Root, i), m.Root.StorageRecord(i)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("not removed: %s %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(stage, "userdata.img")); err != nil {
		t.Fatal("removed unrelated import files", err)
	}
}
