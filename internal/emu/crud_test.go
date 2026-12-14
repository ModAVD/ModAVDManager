//go:build windows

package emu

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"modavd/internal/win"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A keepalive-only edit must also work on a legacy instance without rewriting
// its hardware settings. Missing means off. An unreadable switch preserves apps.
func TestUpdateAppKeepalive(t *testing.T) {
	m, _ := opsTestManager(t)
	i := createFiles(t, m, nil)
	if m.mustInfo(t, i).Config.AppKeepalive {
		t.Fatal("missing appKeepalive must default to off")
	}
	path := avd.ConfigPath(m.Root, i)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		res, err := m.Update(context.Background(), i, UpdateRequest{AppKeepalive: &on})
		if err != nil {
			t.Fatal(err)
		}
		saved, valid := m.Root.InstanceMeta(i).Get(appKeepaliveKey).BoolVal()
		if !valid || saved != on || res.Instance.Config.AppKeepalive != on || res.Applied["app_keepalive"] != on {
			t.Fatalf("keepalive %v: persisted %v/%v, result %+v", on, saved, valid, res)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatalf("config.ini changed or unreadable: %v", err)
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{appKeepaliveKey: jsonord.NewString("invalid")}); err != nil {
		t.Fatal(err)
	}
	if !m.mustInfo(t, i).Config.AppKeepalive {
		t.Fatal("malformed keepalive switch must preserve apps")
	}
}

// TestUpdateRefusesUnreadableEngine: the list shows an unreadable mas-avd.json
// as classic, but a settings write reads the engine strictly: the whole request
// is refused before anything is written.
func TestUpdateRefusesUnreadableEngine(t *testing.T) {
	m, _ := opsTestManager(t)
	i := createFiles(t, m, nil)
	breakMetadata(t, m)
	on := true
	_, err := m.Update(context.Background(), i, UpdateRequest{AppKeepalive: &on})
	if errs.CodeOf(err) != errs.MetadataUnreadable ||
		!strings.Contains(err.Error(), "读不到实例 "+strconv.Itoa(i)+" 的引擎类型，没有修改") {
		t.Fatalf("update with unreadable metadata: %v", err)
	}
	if got, _ := os.ReadFile(m.Root.MetadataPath()); string(got) != `{"broken": ` {
		t.Errorf("metadata rewritten: %q", got)
	}
}

// TestUpdateRechecksEngineAtWrite: the entry is made to read the instance as
// classic; the keepalive write re-reads the engine under the metadata lock,
// sees a next instance and refuses before changing the setting.
func TestUpdateRechecksEngineAtWrite(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	before, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	saved := readInstanceEngine
	readInstanceEngine = func(*Manager, int, string) (engine.Kind, error) { return engine.Classic, nil }
	t.Cleanup(func() { readInstanceEngine = saved })
	on := true
	_, err = m.Update(context.Background(), i, UpdateRequest{AppKeepalive: &on})
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "新引擎第一版不支持应用保活") {
		t.Fatalf("keepalive written despite the engine: %v", err)
	}
	if after, _ := os.ReadFile(m.Root.MetadataPath()); string(after) != string(before) {
		t.Errorf("metadata changed:\n got %s\nwant %s", after, before)
	}
}

// TestDeleteKeepsOtherInstancesFiles: deleting one instance removes only its own auxiliary files. Instance numbers
// are prefixes of each other (1 of 10 and 12), so the match has to end at the dot after the number.
func TestDeleteKeepsOtherInstancesFiles(t *testing.T) {
	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{} }
	t.Cleanup(func() { qemuScan = saved })
	m := New(managerTestRoot(t, 1, 10, 12), nil)
	aux := func(i int) []string {
		return []string{
			m.lockPath(i, "start"),
			m.lockPath(i, "stop"),
			m.lockPath(i, "watch"),
			m.Root.ConfigLockPath(i),
			m.bootRecordPath(i),
		}
	}
	files := map[int][]string{}
	for _, i := range []int{1, 10, 12} {
		files[i] = aux(i)
		for _, p := range files[i] {
			writeTestFile(t, p, "")
		}
	}
	if _, err := m.Delete(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{10, 12} {
		for _, p := range files[i] {
			if !fileOrDirExists(p) {
				t.Errorf("deleting 1 removed %d's file %s", i, filepath.Base(p))
			}
		}
	}
	for _, p := range files[1] {
		if fileOrDirExists(p) {
			t.Errorf("1's file left: %s", filepath.Base(p))
		}
	}
	// The removal helper itself refuses another instance's path, even one computed wrong.
	m.removeInstanceFile(1, files[10][0])
	if !fileOrDirExists(files[10][0]) {
		t.Error("removeInstanceFile(1, 10's start lock) removed it")
	}
}

// Leftovers of a delete or create that stopped half-way are deleted like AUTO-MAS's delete_instance does (it lets
// NOT_FOUND through to delete_instance_files), and an explicit create on such an index says how to clear it.
func TestDeleteHalfInstances(t *testing.T) {
	m, logs := opsTestManager(t)
	ctx := context.Background()
	create := func(i int) {
		t.Helper()
		_, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &i})
		opsSkipIfNotImplemented(t, err)
		if err != nil {
			t.Fatal(err)
		}
	}
	deleted := func(label string, i int) {
		t.Helper()
		del, err := m.Delete(ctx, i)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if del.Index != i || del.Name != root.AvdName(i) || del.Path != avd.Dir(m.Root, i) {
			t.Fatalf("%s: result %+v", label, del)
		}
		if left := instanceLeftovers(m.Root, i); len(left) != 0 {
			t.Fatalf("%s: left %v", label, left)
		}
		for _, p := range []string{m.lockPath(i, "start"), m.lockPath(i, "stop"), m.Root.ConfigLockPath(i)} {
			if fileOrDirExists(p) {
				t.Errorf("%s: %s left", label, p)
			}
		}
	}

	// A delete that failed half-way (a held data disk): config.ini went, the disk and mas_0.ini stayed.
	create(0)
	writeTestFile(t, filepath.Join(avd.Dir(m.Root, 0), "userdata-qemu.img"), "disk")
	if err := os.Remove(avd.ConfigPath(m.Root, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Info(ctx, 0); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("not an instance any more: %v", err)
	}
	zero := 0
	_, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &zero})
	if errs.CodeOf(err) != errs.AlreadyExists || !strings.Contains(err.Error(), "不完整") ||
		!strings.Contains(err.Error(), "modavd delete 0 --yes") {
		t.Fatalf("explicit create on leftovers: %v", err)
	}
	deleted("directory without config.ini", 0)
	if !strings.Contains(strings.Join(logs.Messages(), "\n"), "ModAVD 实例 0 不完整（只剩：") {
		t.Errorf("leftovers not reported: %q", logs.Messages())
	}
	create(0) // the index is usable again

	// A create killed before mas_1.ini: the directory with config.ini.
	writeTestFile(t, avd.ConfigPath(m.Root, 1), "avd.name=mas_1\n")
	deleted("directory without .ini", 1)

	// mas_2.ini alone.
	writeTestFile(t, avd.IniPath(m.Root, 2), "path.rel=avd\\mas_2.avd\n")
	deleted(".ini only", 2)

	// instances.3 alone (the metadata write of a delete failed).
	if err := m.Root.UpdateInstanceMeta(3, map[string]*jsonord.Value{"memoryMb": jsonord.NewInt(4096)}); err != nil {
		t.Fatal(err)
	}
	deleted("metadata only", 3)

	// Nothing at all.
	if _, err := m.Delete(ctx, 4); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("nothing there: %v", err)
	}

	// Leftovers are still refused while their qemu runs or a start holds the lock.
	writeTestFile(t, avd.IniPath(m.Root, 6), "")
	saved := qemuScan
	qemuScan = func(indexes []int) map[int]win.Process { return map[int]win.Process{6: {PID: 4242}} }
	_, err = m.Delete(ctx, 6)
	qemuScan = saved
	if errs.CodeOf(err) != errs.Busy || !fileOrDirExists(avd.IniPath(m.Root, 6)) {
		t.Fatalf("running: %v", err)
	}
	wantErrorDetails(t, err, map[string]string{errs.Reason: "running"})
	l, ok, err := win.TryLock(m.lockPath(6, "start"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	_, err = m.Delete(ctx, 6)
	l.Unlock()
	if errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "正在启动") {
		t.Fatalf("starting: %v", err)
	}
	deleted(".ini only, after all", 6)

	// A junction as the leftover directory is not followed; what it points to stays.
	target := filepath.Join(testutil.TempDir(t), "elsewhere")
	writeTestFile(t, filepath.Join(target, "userdata-qemu.img"), "someone else's disk")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", avd.Dir(m.Root, 7), target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	defer os.Remove(avd.Dir(m.Root, 7))
	if _, err := m.Delete(ctx, 7); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("junction: %v", err)
	}
	if !fileOrDirExists(filepath.Join(target, "userdata-qemu.img")) {
		t.Fatal("junction target touched")
	}
}
