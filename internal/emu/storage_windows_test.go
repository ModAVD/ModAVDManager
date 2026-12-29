package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"modavd/internal/avd"
	"modavd/internal/diagnostics"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/pagestate"
	"modavd/internal/root"
)

func forgetFixture(t *testing.T) (*Manager, int, int, string) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	m, _, src, _, _ := nextCloneSetup(t)
	copy, err := m.Clone(t.Context(), src, CloneRequest{StorageDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return m, src, copy.Instance.Index, copy.Instance.Path
}

func TestPollExternalStorageComesBack(t *testing.T) {
	m, _, i, dir := forgetFixture(t)
	withVar(t, &qemuScan, func([]int) map[int]host.Process { return nil })
	check := func(missing bool) {
		t.Helper()
		list, err := m.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range list.Instances {
			if row.Index == i {
				wantPath := dir
				if missing {
					wantPath = ""
				}
				if row.StorageUnavailable != missing || row.Status != StatusOffline || row.Path != wantPath {
					t.Fatalf("storage missing=%v: %+v", missing, row)
				}
				return
			}
		}
		t.Fatalf("missing instance %d", i)
	}
	check(false)
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := os.Rename(dir+".away", dir); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestForgetStorageGuards(t *testing.T) {
	m, src, i, dir := forgetFixture(t)
	ctx := t.Context()
	for _, index := range []int{src, i, root.ReservedIndex, -1, root.MaxIndex + 1} {
		if err := m.ForgetStorage(ctx, index); err == nil {
			t.Fatalf("accepted slot %d", index)
		}
	}
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := m.ForgetStorage(canceled, i); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("cancellation: %v", err)
	}
	for _, kind := range []string{"disk", "create", "start", "stop", "guest", bridgeTaskLock} {
		lock, ok, err := host.TryLock(m.lockPath(i, kind))
		if err != nil || !ok {
			t.Fatal(err)
		}
		err = m.ForgetStorage(ctx, i)
		lock.Unlock()
		if errs.CodeOf(err) != errs.Busy {
			t.Fatalf("lock %s: %v", kind, err)
		}
	}
	saved := qemuScan
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: {PID: 42}} }
	err := m.ForgetStorage(ctx, i)
	qemuScan = saved
	if errs.CodeOf(err) != errs.Busy {
		t.Fatalf("running instance: %v", err)
	}
	local := m.Root.DefaultInstanceDir(i)
	writeTestFile(t, filepath.Join(local, "data"), "keep")
	if err := m.ForgetStorage(ctx, i); err == nil {
		t.Fatal("accepted conflicting local directory")
	}
	if err := os.Rename(local, local+".away"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{avd.IniPath(m.Root, i), m.Root.StorageRecord(i), m.Root.MetadataPath()} {
		if err := os.Rename(path, path+".away"); err != nil {
			t.Fatal(err)
		}
		if err := m.ForgetStorage(ctx, i); err == nil {
			t.Fatalf("missing %s", path)
		}
		writeTestFile(t, path, "invalid")
		if err := m.ForgetStorage(ctx, i); err == nil {
			t.Fatalf("invalid %s", path)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".away", path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(dir+".away", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := m.instance(i); err != nil {
		t.Fatalf("refusal damaged registration: %v", err)
	}
}

func TestForgetStorageDiagnostics(t *testing.T) {
	m, _, i, dir := forgetFixture(t)
	if err := diagnostics.Set(m.Root, i, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if err := m.ForgetStorage(ctx, i); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir+".away", root.StorageOwner)); err != nil {
		t.Fatal(err)
	}
	if m.Root.HasInstanceMeta(i) {
		t.Fatal("diagnostics metadata retained")
	}
}

func TestForgetStorageRechecksRegistration(t *testing.T) {
	m, _, i, dir := forgetFixture(t)
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	commit, err := m.Root.PrepareStorageForget(t.Context(), i)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".away", dir); err != nil {
		t.Fatal(err)
	}
	lock, err := m.Root.LockInstanceConfig(i)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	called := false
	err = commit(func() error { called = true; return nil })
	if err == nil || called || !m.Root.HasInstanceMeta(i) {
		t.Fatalf("released restored registration: %v, cleanup=%t", err, called)
	}
}

func TestForgetStorageRetry(t *testing.T) {
	m, src, i, dir := forgetFixture(t)
	ctx := t.Context()
	key := strconv.Itoa(i)
	if _, err := pagestate.Save(m.Root.Dir, pagestate.Change{See: []string{key + ":notice"}, Apps: map[string][]string{key: {"com.example.game"}}}); err != nil {
		t.Fatal(err)
	}
	icons := filepath.Join(m.Root.AppIconsDir(), root.AvdName(i)+".json")
	writeTestFile(t, icons, "{}")
	cancel := m.creationAttempt().CancelPath(i)
	writeTestFile(t, cancel, "obsolete")
	writeTestFile(t, filepath.Join(dir, "keep"), "external")
	owner, err := os.ReadFile(filepath.Join(dir, root.StorageOwner))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	ini := avd.IniPath(m.Root, i)
	ptr, err := windows.UTF16PtrFromString(ini)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = m.ForgetStorage(ctx, i)
	windows.CloseHandle(h)
	if err == nil {
		t.Fatal("forgot a locked registration")
	}
	if next, err := m.FreeIndex(); err != nil || next == i {
		t.Fatalf("slot released on failure: %d %v", next, err)
	}
	// Even if the disk comes back during the retry, only local files may go.
	if err := os.Rename(dir+".away", dir); err != nil {
		t.Fatal(err)
	}
	if err := m.ForgetStorage(ctx, i); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{ini, m.Root.StorageRecord(i), icons, cancel, m.Root.ConfigLockPath(i), m.lockPath(i, "create"), m.lockPath(i, "crash-copy")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("leftover %s: %v", path, err)
		}
	}
	state, err := pagestate.Load(m.Root.Dir)
	if err != nil || len(state.Apps) != 0 || len(state.Seen) != 0 || m.Root.HasInstanceMeta(i) {
		t.Fatalf("slot state: %+v %v", state, err)
	}
	if _, err := m.instance(src); err != nil {
		t.Fatal(err)
	}
	if next, err := m.FreeIndex(); err != nil || next != i {
		t.Fatalf("reuse: %d %v, wanted %d", next, err, i)
	}
	for name, want := range map[string]string{"keep": "external", root.StorageOwner: string(owner)} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Fatalf("changed %s: %v", name, err)
		}
	}
}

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

func storageCard(t *testing.T, m *Manager, i int) InstanceInfo {
	t.Helper()
	list, err := m.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range list.Instances {
		if in.Index == i {
			return in
		}
	}
	t.Fatalf("missing card %d", i)
	return InstanceInfo{}
}

func TestOfflineInterruptedExternalClone(t *testing.T) {
	m, src, i, dir := forgetFixture(t)
	// Only the registration has been committed when the destination goes offline.
	if err := os.Remove(avd.IniPath(m.Root, i)); err != nil {
		t.Fatal(err)
	}
	if err := m.Root.RemoveInstanceMeta(i); err != nil {
		t.Fatal(err)
	}
	offline := dir + ".offline"
	if err := os.Rename(dir, offline); err != nil {
		t.Fatal(err)
	}
	if in := storageCard(t, m, i); !in.StorageUnavailable || in.StorageRemoving || in.Path != "" {
		t.Fatalf("wrong recovery card: %+v", in)
	}
	if _, err := m.ResumeStorageRemoval(t.Context(), i); err == nil {
		t.Fatal("resumed deletion of an offline copy")
	}
	lock, ok, err := host.TryLock(m.lockPath(i, "create"))
	if err != nil || !ok {
		t.Fatal(err)
	}
	busy := storageCard(t, m, i)
	lock.Unlock()
	if busy.Status != StatusCreating || busy.Creation != creationCreating {
		t.Fatalf("copy still has create lock: %+v", busy)
	}
	if err := m.ForgetStorage(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(offline, root.StorageOwner)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.instance(src); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.Root.StorageRecord(i)); !os.IsNotExist(err) {
		t.Fatalf("registration still present: %v", err)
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
	if !strings.Contains(err.Error(), "无法删除实例的数据文件夹") {
		t.Errorf("missing deletion context: %v", err)
	}
	if _, err := m.Root.ResolveInstanceDir(i); errs.DetailsOf(err)[errs.Reason] != "storage_removing" {
		t.Errorf("missing recovery state: %v", err)
	}
	if _, err := m.instance(i); err == nil {
		t.Fatal("opened a finalizing directory")
	}
	if in := storageCard(t, m, i); !in.StorageUnavailable || !in.StorageRemoving || in.Path != "" {
		t.Fatalf("expected pending deletion: %+v", in)
	}
	if err := m.ForgetStorage(t.Context(), i); err == nil {
		t.Fatal("forgot a directory that can be deleted")
	}
	resume, err := m.Root.PrepareStorageResume(i)
	if err != nil {
		t.Fatal(err)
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
	if _, err := m.ResumeStorageRemoval(t.Context(), i); err != nil {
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
	// A stale dialog must never turn into an ordinary delete of a reused slot.
	for _, location := range []string{parent, ""} {
		copy, err := m.Clone(t.Context(), src, CloneRequest{StorageDir: location})
		if err != nil || copy.Instance.Index != i {
			t.Fatalf("slot reuse: %v, %v", copy, err)
		}
		if _, err := m.ResumeStorageRemoval(t.Context(), i); errs.CodeOf(err) != errs.NotReady {
			t.Fatalf("resumed against new instance: %v", err)
		}
		if err := avd.Delete(m.Root, i, resume); err == nil {
			t.Fatal("stale confirmation deleted a different instance")
		}
		if _, err := m.instance(i); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Delete(t.Context(), i); err != nil {
			t.Fatal(err)
		}
	}
}
