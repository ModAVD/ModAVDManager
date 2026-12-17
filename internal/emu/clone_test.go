//go:build windows

package emu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"modavd/internal/avd"
	"modavd/internal/bosskey"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/keymap"
	"modavd/internal/root"
	"modavd/internal/win"
)

// fakeCloneQemuImg stands in for qemu-img (nothing is started): info answers from backing (by file base name),
// convert writes the target, rebase fails when rebaseCode is not 0. calls records every run.
type fakeCloneQemuImg struct {
	mu         sync.Mutex
	backing    map[string]string // base name -> backing-filename
	snapshots  map[string]bool
	rebaseCode int
	calls      [][]string
}

func (f *fakeCloneQemuImg) run(_ *Manager, _ context.Context, _ time.Duration, args ...string) ([]byte, []byte, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string(nil), args...))
	switch args[0] {
	case "info":
		img := args[len(args)-1]
		b := f.backing[filepath.Base(img)]
		snaps := "[]"
		if f.snapshots[filepath.Base(img)] {
			snaps = `[{"id":"1"}]`
		}
		js := fmt.Sprintf(`{"format":"qcow2","virtual-size":1024,"backing-filename":%q,"backing-filename-format":"qcow2","snapshots":%s}`,
			b, snaps)
		return []byte(js), nil, 0, nil
	case "convert":
		if err := os.WriteFile(args[len(args)-1], []byte("flattened"), 0o644); err != nil {
			return nil, nil, 0, err
		}
		return nil, nil, 0, nil
	case "rebase":
		return nil, []byte("rebase says no"), f.rebaseCode, nil
	}
	return nil, []byte("unexpected"), 1, nil
}

func (f *fakeCloneQemuImg) ran(verb string) [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]string
	for _, c := range f.calls {
		if c[0] == verb {
			out = append(out, c)
		}
	}
	return out
}

// cloneTestSetup is a test root (never the real one) with a next instance 0 holding a small fake instance directory,
// a fake qemu-img and plenty of fake free space. New instances are Android 17 only, and copying a classic one is
// refused (TestCloneRefusesClassic).
func cloneTestSetup(t *testing.T) (*Manager, *fakeCloneQemuImg, *avd.Instance) {
	t.Helper()
	m, _ := opsTestManager(t)
	// Clone tests expect indexes 1 and 2. Keep their ports off the default instance range.
	writeTestFile(t, filepath.Join(m.Root.Dir, root.MetadataFile),
		`{"portBase": 21000, "adbServerPort": 21099, "scriptAdbServerPort": 21098}`)
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, m.Root, spec)
	zero := 0
	if _, err := m.Create(context.Background(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &zero, Title: "源实例"}); err != nil {
		opsSkipIfNotImplemented(t, err)
		t.Fatal(err)
	}
	in, err := m.instance(0)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"userdata-qemu.img":        "base",
		"userdata-qemu.img.qcow2":  strings.Repeat("game data ", 1000),
		"cache.img.qcow2":          "cache",
		"system.img.qcow2":         "system overlay",
		"encryptionkey.img":        "key",
		"hardware-qemu.ini":        `disk.dataPartition.path = C:\elsewhere\mas_0.avd\userdata-qemu.img`,
		"emu-launch-params.txt":    "mas_0",
		"multiinstance.lock":       "",
		"config.ini.modavd-99.tmp": "dead writer",
		filepath.Join("snapshots", "default_boot", "ram.img"): "ram",
		filepath.Join("data", "misc", "pstore", "pstore.bin"): "pstore",
	} {
		writeTestFile(t, filepath.Join(in.Dir, name), content)
	}
	if err := m.Root.EditInstanceMeta(0, func(o *jsonord.Obj) error {
		o.Set("sound", jsonord.NewBool(true))
		o.Set("bridge", jsonord.NewBool(true))
		o.Set(bosskey.MetaKey, jsonord.NewString("Ctrl+Alt+0"))
		o.Set("diagnostics", jsonord.NewBool(false))
		o.Set("initialized", jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fake := &fakeCloneQemuImg{backing: map[string]string{"userdata-qemu.img.qcow2": "userdata-qemu.img"}}
	savedRun, savedFree := cloneRunQemuImg, cloneDiskFree
	cloneRunQemuImg = fake.run
	cloneDiskFree = func(string) (uint64, error) { return 1 << 40, nil }
	t.Cleanup(func() { cloneRunQemuImg, cloneDiskFree = savedRun, savedFree })
	return m, fake, in
}

// nothingOf1: no trace of instance 1 (the clone's index) is left: files, metadata, lock files.
func nothingOf1(t *testing.T, m *Manager, label string) {
	t.Helper()
	if left := instanceLeftovers(m.Root, 1); len(left) != 0 {
		t.Errorf("%s: left %v", label, left)
	}
	for _, kind := range []string{"create", "stop"} {
		if fileOrDirExists(m.lockPath(1, kind)) {
			t.Errorf("%s: lock file %s left", label, kind)
		}
	}
}

// nextCloneSetup: cloneTestSetup's manager with a next instance (files only)
// beside the classic one, and that instance's image directory.
func nextCloneSetup(t *testing.T) (m *Manager, fake *fakeCloneQemuImg, i int, dir, imageDir string) {
	t.Helper()
	m, fake, _ = cloneTestSetup(t)
	i = nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	return m, fake, i, in.Dir, filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir)
}

// TestCloneNextKeepsKeydisk: the new engine's key disk is copied whole, with
// its backing to the image directory (never flattened or rebased); the data
// disk's own relative chain stays as it is; the copy keeps the engine and gets
// its own identity keys.
func TestCloneNextKeepsKeydisk(t *testing.T) {
	m, fake, i, dir, imageDir := nextCloneSetup(t)
	keyImage := filepath.Join(imageDir, "encryptionkey.img")
	writeTestFile(t, keyImage, "the root key image")
	keyOverlay := filepath.Join(dir, "encryptionkey.img.qcow2")
	writeTestFile(t, keyOverlay, strings.Repeat("key overlay ", 100))
	writeTestFile(t, filepath.Join(dir, "userdata.img.qcow2"), strings.Repeat("data overlay ", 100))
	const logical = 64 << 20
	sparseTestFile(t, filepath.Join(dir, "userdata.img"), logical, map[int64][]byte{
		0:              []byte("header"),
		8 << 20:        bytes.Repeat([]byte("data "), 1024),
		logical - 4096: []byte("tail"),
	})
	fake.backing["userdata.img.qcow2"] = "userdata.img"
	fake.backing["encryptionkey.img.qcow2"] = keyImage
	keyBefore := fileHash(t, keyOverlay)
	overlayBefore := fileHash(t, filepath.Join(dir, "userdata.img.qcow2"))

	res, err := m.Clone(context.Background(), i, CloneRequest{})
	if err != nil {
		t.Fatal(err)
	}
	dst := res.Instance.Path
	if res.Instance.Engine != string(engine.Next) {
		t.Errorf("copy engine = %q, want next", res.Instance.Engine)
	}
	if got := fileHash(t, filepath.Join(dst, "encryptionkey.img.qcow2")); got != keyBefore {
		t.Errorf("the key disk changed: %x != %x", got, keyBefore)
	}
	if got := fileHash(t, filepath.Join(dst, "userdata.img.qcow2")); got != overlayBefore {
		t.Errorf("the data overlay changed (its backing must stay relative): %x != %x", got, overlayBefore)
	}
	if fi, err := os.Stat(filepath.Join(dst, "userdata.img")); err != nil || fi.Size() != logical {
		t.Errorf("the sparse data disk copy: %v %v", fi, err)
	} else if got := cloneOccupied(filepath.Join(dst, "userdata.img"), logical); got >= logical/4 {
		t.Errorf("the data disk copy occupies %d of %d: not sparse", got, logical)
	}
	if calls := fake.ran("convert"); len(calls) != 0 {
		t.Errorf("a disk was flattened: %v", calls)
	}
	if calls := fake.ran("rebase"); len(calls) != 0 {
		t.Errorf("a backing was rewritten: %v", calls)
	}
	if k, ok := engine.Of(m.Root.InstanceMeta(res.Instance.Index)); !ok || k != engine.Next {
		t.Errorf("copy metadata engine = %q, %v", k, ok)
	}
	cfg, err := avd.ReadIni(avd.ConfigPath(m.Root, res.Instance.Index))
	if err != nil {
		t.Fatal(err)
	}
	name := root.AvdName(res.Instance.Index)
	if cfg.Value("avd.id") != name || cfg.Value("avd.name") != name {
		t.Errorf("copy identity: avd.id=%q avd.name=%q, want %s", cfg.Value("avd.id"), cfg.Value("avd.name"), name)
	}
	if ini, err := avd.ReadIni(avd.IniPath(m.Root, res.Instance.Index)); err != nil || ini.Value("path") != dst {
		t.Errorf("copy .ini path: %v %v, want %s", ini, err, dst)
	}
}

// TestCloneNextRefusesKeydiskBackingOutside: a key disk whose backing is not
// the instance's image, or whose backing file is missing, refuses the copy
// before anything is written (a flattened copy would not boot).
func TestCloneNextRefusesKeydiskBackingOutside(t *testing.T) {
	for _, c := range []struct {
		name    string
		backing func(imageDir string) string
		write   bool
		want    string
	}{
		{"elsewhere", func(imageDir string) string { return filepath.Join(filepath.Dir(imageDir), "encryptionkey.img") }, true, "不是这台实例镜像目录里的"},
		{"missing", func(imageDir string) string { return filepath.Join(imageDir, "encryptionkey.img") }, false, "不存在"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, fake, i, dir, imageDir := nextCloneSetup(t)
			backing := c.backing(imageDir)
			if c.write {
				writeTestFile(t, backing, "key image")
			}
			writeTestFile(t, filepath.Join(dir, "encryptionkey.img.qcow2"), "key overlay")
			fake.backing["encryptionkey.img.qcow2"] = backing
			before, err := os.ReadFile(m.Root.MetadataPath())
			if err != nil {
				t.Fatal(err)
			}
			_, err = m.Clone(context.Background(), i, CloneRequest{})
			if errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("clone with a bad key disk backing: %v", err)
			}
			if after, _ := os.ReadFile(m.Root.MetadataPath()); !bytes.Equal(before, after) {
				t.Error("metadata changed")
			}
			if calls := fake.ran("convert"); len(calls) != 0 {
				t.Errorf("qemu-img convert ran: %v", calls)
			}
			nothingOfOtherInstances(t, m, 0, i)
		})
	}
}

// TestCloneNextWithoutKeydisk: an instance that never booted has no key disk
// overlay; the copy carries the rest over without one (the existing handling:
// a disk the source does not have is simply not copied) and nothing is refused.
func TestCloneNextWithoutKeydisk(t *testing.T) {
	m, fake, i, _, _ := nextCloneSetup(t)
	res, err := m.Clone(context.Background(), i, CloneRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if fileOrDirExists(filepath.Join(res.Instance.Path, "encryptionkey.img.qcow2")) {
		t.Error("a key disk appeared in the copy")
	}
	for _, c := range fake.ran("info") {
		if strings.EqualFold(filepath.Base(c[len(c)-1]), "encryptionkey.img.qcow2") {
			t.Errorf("the missing key disk was inspected: %v", c)
		}
	}
}

// avdHomeNames is what avd\ holds, to see that a refused clone changed nothing.
func avdHomeNames(t *testing.T, m *Manager) string {
	t.Helper()
	entries, err := os.ReadDir(m.Root.AvdHome())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, "\n")
}

// breakMetadata makes mas-avd.json unreadable (invalid JSON), as a file held
// by another program or a broken write would be.
func breakMetadata(t *testing.T, m *Manager) {
	t.Helper()
	if err := os.WriteFile(m.Root.MetadataPath(), []byte(`{"broken": `), 0o644); err != nil {
		t.Fatal(err)
	}
}

// nothingOfOtherInstances: after a rolled-back clone, nothing of any index but
// keep exists: no .ini, directory or metadata entry, and no create / stop lock.
// The target index is not fixed (freeIndex skips indexes whose ports are busy).
func nothingOfOtherInstances(t *testing.T, m *Manager, keep ...int) {
	t.Helper()
	kept := map[int]bool{}
	for _, i := range keep {
		kept[i] = true
	}
	for i := 0; i <= root.MaxIndex; i++ {
		if kept[i] || !root.ValidIndex(i) {
			continue
		}
		if left := instanceLeftovers(m.Root, i); len(left) != 0 {
			t.Errorf("leftover of instance %d: %v", i, left)
		}
		for _, kind := range []string{"create", "stop"} {
			if fileOrDirExists(m.lockPath(i, kind)) {
				t.Errorf("lock file of instance %d left: %s", i, kind)
			}
		}
	}
}

// TestCloneRefusesNextWhenEngineUnreadable: the list shows an unreadable
// mas-avd.json as classic, but Clone reads the source's engine strictly: a next
// instance whose metadata cannot be read is refused, no target directory or
// file appears, qemu-img does not run and mas-avd.json is not rewritten.
func TestCloneRefusesNextWhenEngineUnreadable(t *testing.T) {
	m, fake, _ := cloneTestSetup(t)
	i := nextInstance(t, m)
	before := avdHomeNames(t, m)
	breakMetadata(t, m)
	_, err := m.Clone(context.Background(), i, CloneRequest{})
	if errs.CodeOf(err) != errs.MetadataUnreadable ||
		!strings.Contains(err.Error(), "读不到实例 "+fmt.Sprint(i)+" 的引擎类型，没有复制") {
		t.Fatalf("clone with unreadable metadata: %v", err)
	}
	if after := avdHomeNames(t, m); after != before {
		t.Errorf("the refused clone changed the avd directory: %q -> %q", before, after)
	}
	if got, _ := os.ReadFile(m.Root.MetadataPath()); string(got) != `{"broken": ` {
		t.Errorf("metadata rewritten: %q", got)
	}
	if len(fake.calls) != 0 {
		t.Errorf("qemu-img ran for a refused clone: %v", fake.calls)
	}
}

// TestCloneRefusesClassic: copying a classic instance would make another Android 14
// instance, which is retired. Nothing is copied.
func TestCloneRefusesClassic(t *testing.T) {
	m, _ := opsTestManager(t)
	created, err := m.Create(context.Background(), CreateRequest{filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Clone(context.Background(), created.Index, CloneRequest{})
	if errs.CodeOf(err) != errs.Usage || !strings.Contains(err.Error(), avd.ClassicCreationRetired) {
		t.Fatalf("clone of a classic instance: %v", err)
	}
	nothingOfOtherInstances(t, m, created.Index)
}

// TestCloneRefusesWhenEngineUnreadable: the strict read refuses a source when
// its metadata cannot be read: no copy without a readable engine (a readable
// source still copies, TestCloneCopiesInstance). Nothing is written and the
// metadata stays as it was.
func TestCloneRefusesWhenEngineUnreadable(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	before := avdHomeNames(t, m)
	breakMetadata(t, m)
	_, err := m.Clone(context.Background(), 0, CloneRequest{})
	if errs.CodeOf(err) != errs.MetadataUnreadable ||
		!strings.Contains(err.Error(), "读不到实例 0 的引擎类型，没有复制") {
		t.Fatalf("clone with unreadable metadata: %v", err)
	}
	if after := avdHomeNames(t, m); after != before {
		t.Errorf("the refused clone changed the avd directory: %q -> %q", before, after)
	}
	if got, _ := os.ReadFile(m.Root.MetadataPath()); string(got) != `{"broken": ` {
		t.Errorf("metadata rewritten: %q", got)
	}
}

// TestCloneRegistersNothingForUnknownEngine: the entry is made to read the
// source as classic (as the list would show a failed read); the registration
// reads the real metadata, sees an engine this version does not know and
// refuses the copy, and the copied files are rolled back.
func TestCloneRegistersNothingForUnknownEngine(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	i := nextInstance(t, m)
	if err := m.Root.EditInstanceMeta(i, func(o *jsonord.Obj) error {
		o.Set(root.InstanceEngineKey, jsonord.NewString("bogus"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	saved := cloneSourceEngine
	cloneSourceEngine = func(*Manager, int) (engine.Kind, error) { return engine.Next, nil }
	t.Cleanup(func() { cloneSourceEngine = saved })
	_, err := m.Clone(context.Background(), i, CloneRequest{})
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "引擎这一版不认识") {
		t.Fatalf("clone registered despite the engine: %v", err)
	}
	nothingOfOtherInstances(t, m, 0, i)
}

func TestCloneCopiesInstance(t *testing.T) {
	m, fake, src := cloneTestSetup(t)
	var steps []Progress
	res, err := m.Clone(context.Background(), 0, CloneRequest{Title: "副本", Progress: func(p Progress) { steps = append(steps, p) }})
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != 0 || res.Instance.Index != 1 || res.Instance.Title != "副本" || res.Instance.Status != StatusOffline {
		t.Fatalf("result %+v", res)
	}
	dst := avd.Dir(m.Root, 1)
	for _, name := range []string{"userdata-qemu.img", "userdata-qemu.img.qcow2", "cache.img.qcow2", "system.img.qcow2",
		"encryptionkey.img", filepath.Join("data", "misc", "pstore", "pstore.bin")} {
		a, err := os.ReadFile(filepath.Join(src.Dir, name))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || !bytes.Equal(a, b) {
			t.Errorf("%s not copied: %v", name, err)
		}
	}
	for _, name := range []string{"hardware-qemu.ini", "emu-launch-params.txt", "multiinstance.lock", "snapshots",
		"config.ini.modavd-99.tmp"} {
		if fileOrDirExists(filepath.Join(dst, name)) {
			t.Errorf("%s copied", name)
		}
	}
	// what is in the copy, config.ini as copied (RegisterCopy rewrites it afterwards) and the bridge marker included
	var copiedFiles uint64
	filepathWalkSizes(t, dst, &copiedFiles)
	cfgSize := func(dir string) int64 { fi, _ := os.Stat(filepath.Join(dir, "config.ini")); return fi.Size() }
	want := int64(copiedFiles) - cfgSize(dst) + cfgSize(src.Dir)
	if res.CopiedBytes != want {
		t.Errorf("copied %d bytes, want %d", res.CopiedBytes, want)
	}
	// A Next instance has its own system overlay inside the instance directory (the Android 14 one was the shared
	// image's and was not asked). It is part of the copy, so its backing is inspected, and only the copy's own file:
	// never the shared image. The relative data disk chain needs nothing.
	seen := false
	for _, c := range fake.ran("info") {
		if strings.EqualFold(filepath.Base(c[len(c)-1]), "system.img.qcow2") {
			seen = true
			if rel, err := filepath.Rel(src.Dir, c[len(c)-1]); err != nil || strings.HasPrefix(rel, "..") {
				t.Errorf("system overlay outside the source instance inspected: %v", c)
			}
		}
	}
	if !seen {
		t.Errorf("the instance's own system overlay was not inspected: %v", fake.calls)
	}
	if len(fake.ran("rebase"))+len(fake.ran("convert")) != 0 {
		t.Errorf("relative backing rewritten: %v", fake.calls)
	}

	cfg, err := avd.ReadIni(avd.ConfigPath(m.Root, 1))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Value("avd.name") != "mas_1" || cfg.Value("avd.id") != "mas_1" || cfg.Value("avd.ini.displayname") != "副本" ||
		cfg.Value("hw.ramSize") != src.Config.Value("hw.ramSize") || cfg.Value("hw.lcd.vsync") != src.Config.Value("hw.lcd.vsync") {
		t.Errorf("config.ini %v", cfg.Encode())
	}
	ini, err := avd.ReadIni(avd.IniPath(m.Root, 1))
	if err != nil || ini.Value("path") != dst || ini.Value("path.rel") != filepath.Join("avd", "mas_1.avd") {
		t.Errorf("mas_1.ini %v %v", ini, err)
	}
	meta := m.Root.InstanceMeta(1)
	if s, _ := meta.Get("sound").BoolVal(); !s {
		t.Error("sound not carried over")
	}
	if b, _ := meta.Get("initialized").BoolVal(); !b {
		t.Error("initialized not carried over")
	}
	for _, k := range []string{bosskey.MetaKey, "diagnostics", "creationState"} {
		if meta.Has(k) {
			t.Errorf("%s carried over", k)
		}
	}
	if c, _ := meta.Get("createdAt").Str(); c == "" {
		t.Error("no createdAt")
	}
	// the source is as it was
	if s, _ := m.Root.InstanceMeta(0).Get(bosskey.MetaKey).Str(); s != "Ctrl+Alt+0" {
		t.Error("source metadata changed")
	}
	if in0, _ := m.instance(0); in0.Config.Value("avd.name") != "mas_0" || in0.Title != "源实例" {
		t.Errorf("source config changed: %+v", in0)
	}
	if len(steps) < 2 || steps[len(steps)-1].Done != 1000 || steps[0].Step != "copy" {
		t.Errorf("progress %+v", steps)
	}
	// no title: the AVD name, like create
	res, err = m.Clone(context.Background(), 0, CloneRequest{})
	if err != nil || res.Instance.Index != 2 || res.Instance.Title != "mas_2" {
		t.Fatalf("second clone: %+v %v", res, err)
	}
}

// sparseTestFile makes a sparse file: logical bytes long, with data only at the given offsets. It returns what the
// file occupies on disk.
func sparseTestFile(t *testing.T, path string, logical int64, chunks map[int64][]byte) uint64 {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var returned uint32
	if err := windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &returned, nil); err != nil {
		if err == windows.ERROR_INVALID_FUNCTION || err == windows.ERROR_NOT_SUPPORTED {
			t.Skipf("this volume cannot make sparse files: %v", err)
		}
		t.Fatal(err)
	}
	for off, b := range chunks {
		if _, err := f.WriteAt(b, off); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Truncate(logical); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	return uint64(cloneOccupied(path, logical))
}

func fileHash(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out
}

// The new engine's raw data disk is sparse: copying it byte by byte would write its whole logical
// size. The plan counts what it occupies and the copy keeps the holes.
func TestCloneSparseDataDiskStaysSparse(t *testing.T) {
	m, _ := opsTestManager(t)
	srcDir, dstDir := t.TempDir(), t.TempDir()
	const logical = 64 << 20
	payload := bytes.Repeat([]byte("sparse data "), 4096)
	src := filepath.Join(srcDir, "userdata.img")
	occupied := sparseTestFile(t, src, logical, map[int64][]byte{
		0:              []byte("header"),
		4 << 20:        payload,
		logical - 4096: []byte("tail"),
	})
	if occupied >= logical/4 {
		t.Fatalf("the source is not sparse: %d of %d", occupied, logical)
	}
	files, need, err := m.clonePlan(context.Background(), srcDir, engine.Spec{}, "")
	if err != nil || len(files) != 1 {
		t.Fatalf("plan %v: %v", files, err)
	}
	if need != int64(occupied) || need >= logical/4 {
		t.Errorf("plan counts %d bytes, the file occupies %d of %d", need, occupied, logical)
	}
	copied, err := m.cloneCopy(context.Background(), 6, srcDir, dstDir, files, need, nil)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dstDir, "userdata.img")
	target := cloneOccupied(dst, logical)
	if target >= logical/4 {
		t.Errorf("the copy occupies %d of %d: not sparse", target, logical)
	}
	if copied != int64(occupied) {
		t.Errorf("copied %d bytes, the source occupies %d", copied, occupied)
	}
	if a, b := fileHash(t, src), fileHash(t, dst); a != b {
		t.Errorf("the copy's content differs: %x != %x", a, b)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Size() != logical {
		t.Errorf("the copy's length: %v %v", fi, err)
	}
}

// Without a platform that keeps holes, the plan counts the full length the ordinary copy writes, not what the
// sparse source occupies: the space precheck then matches the copy.
func TestClonePlanCountsFullLengthWithoutSparseCopy(t *testing.T) {
	m, _ := opsTestManager(t)
	dir := t.TempDir()
	const logical = 64 << 20
	occupied := sparseTestFile(t, filepath.Join(dir, "userdata.img"), logical, map[int64][]byte{0: []byte("header")})
	if occupied >= logical/4 {
		t.Fatalf("the source is not sparse: %d of %d", occupied, logical)
	}
	saved := cloneSparseCopy
	cloneSparseCopy = false
	defer func() { cloneSparseCopy = saved }()
	files, need, err := m.clonePlan(context.Background(), dir, engine.Spec{}, "")
	if err != nil || len(files) != 1 {
		t.Fatalf("plan %v: %v", files, err)
	}
	if need != logical {
		t.Errorf("plan counts %d bytes, the ordinary copy writes %d", need, logical)
	}
}

// A cancel in the middle of a long allocated range stops the sparse copy at the next block, not at the end of the
// range, and removes the half-written target.
func TestSparseCopyCanceledMidwayRemovesTarget(t *testing.T) {
	dir := t.TempDir()
	const logical = 64 << 20
	payload := bytes.Repeat([]byte("sparse data "), 4096)
	src := filepath.Join(dir, "userdata.img")
	sparseTestFile(t, src, logical, map[int64][]byte{0: payload})
	dst := filepath.Join(dir, "copy.img")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var written int64
	handled, err := sparseCopyFile(ctx, src, dst, logical, make([]byte, 4096), func(n int64) {
		if written += n; written >= 4096 {
			cancel()
		}
	})
	if !handled || errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("handled=%v err=%v, want a canceled sparse copy", handled, err)
	}
	if fileOrDirExists(dst) {
		t.Fatal("the half-written target was left")
	}
}

// When the volume cannot keep the holes the plan counted the source's occupancy, so the ordinary copy checks the
// room again before writing the full length.
func TestCloneFallbackRechecksRoom(t *testing.T) {
	m, _ := opsTestManager(t)
	srcDir, dstDir := t.TempDir(), t.TempDir()
	const logical = 64 << 20
	sparseTestFile(t, filepath.Join(srcDir, "userdata.img"), logical, map[int64][]byte{0: []byte("header")})
	files, need, err := m.clonePlan(context.Background(), srcDir, engine.Spec{}, "")
	if err != nil || len(files) != 1 || need >= logical {
		t.Fatalf("plan %v need %d: %v", files, need, err)
	}
	savedCopy, savedFree := cloneSparseCopyFile, cloneDiskFree
	cloneSparseCopyFile = func(context.Context, string, string, int64, []byte, func(int64)) (bool, error) {
		return false, nil // this volume cannot keep the holes
	}
	cloneDiskFree = func(string) (uint64, error) { return uint64(logical) - 1, nil }
	t.Cleanup(func() { cloneSparseCopyFile, cloneDiskFree = savedCopy, savedFree })
	if _, err := m.cloneCopy(context.Background(), 6, srcDir, dstDir, files, need, nil); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("fallback with no room: %v", err)
	}
}

// A cancel that lands after the last block (the final progress report) must not register the new instance: Clone
// checks once more before registering and rolls the copy back.
func TestCloneDoesNotRegisterAfterCancel(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := m.Clone(ctx, 0, CloneRequest{Progress: func(p Progress) {
		if p.Done == 1000 {
			cancel()
		}
	}})
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("canceled at the end: %v", err)
	}
	nothingOf1(t, m, "canceled at the end")
}

func TestCloneRefusesBusySource(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	ctx := context.Background()

	saved := qemuScan
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{0: {PID: 4242}} }
	_, err := m.Clone(ctx, 0, CloneRequest{})
	qemuScan = saved
	if errs.CodeOf(err) != errs.Busy {
		t.Fatalf("running: %v", err)
	}
	wantErrorDetails(t, err, map[string]string{errs.Reason: "running"})
	nothingOf1(t, m, "running")

	for _, kind := range []string{"start", "stop", "bridge", "create", "disk"} {
		l, ok, err := win.TryLock(m.lockPath(0, kind))
		if err != nil || !ok {
			t.Fatalf("TryLock %s: %v %v", kind, ok, err)
		}
		_, err = m.Clone(ctx, 0, CloneRequest{})
		l.Unlock()
		if errs.CodeOf(err) != errs.Busy {
			t.Fatalf("%s lock held: %v", kind, err)
		}
		wantErrorDetails(t, err, map[string]string{errs.Reason: "locked", errs.Lock: kind})
		nothingOf1(t, m, kind)
	}

	if _, err := m.Clone(ctx, 3, CloneRequest{}); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("missing source: %v", err)
	}
	if _, err := m.Clone(ctx, 0, CloneRequest{Title: "a\nb"}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("bad title: %v", err)
	}
	nothingOf1(t, m, "bad title")
	// a source whose setup failed is refused
	if err := m.setCreation(0, creationFailed, "boom", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Clone(ctx, 0, CloneRequest{}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("create_failed source: %v", err)
	}
	nothingOf1(t, m, "create_failed")
}

func TestCloneRefusesWithoutRoom(t *testing.T) {
	m, _, src := cloneTestSetup(t)
	spec, _ := engine.For(engine.Next)
	_, n, err := m.clonePlan(context.Background(), src.Dir, spec, "")
	if err != nil {
		t.Fatal(err)
	}
	var all uint64
	filepathWalkSizes(t, src.Dir, &all)
	need := uint64(n)
	if need == 0 || need >= all {
		t.Fatalf("plan %d bytes of %d: the skipped files must not count", need, all)
	}
	cloneDiskFree = func(string) (uint64, error) { return need + cloneHeadroom - 1, nil }
	_, err = m.Clone(context.Background(), 0, CloneRequest{})
	if errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("no room: %v", err)
	}
	wantErrorDetails(t, err, map[string]string{errs.Reason: "disk_space"})
	nothingOf1(t, m, "no room")
	// exactly enough: it goes through
	cloneDiskFree = func(string) (uint64, error) { return need + cloneHeadroom, nil }
	if _, err := m.Clone(context.Background(), 0, CloneRequest{}); err != nil {
		t.Fatalf("just enough room: %v", err)
	}
}

func TestCloneRefusesPendingInstallerRecovery(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	if err := m.beginInstallerX(i, ""); err != nil {
		t.Fatal(err)
	}
	j := i + 1
	if _, err := m.Clone(context.Background(), i, CloneRequest{}); !installerXNeedsRecovery(err) {
		t.Fatalf("clone pending source: %v", err)
	}
	if _, err := os.Lstat(avd.Dir(m.Root, j)); !os.IsNotExist(err) {
		t.Fatalf("target was created: %v", err)
	}
}

// filepathWalkSizes adds up every file below dir (more than the clone copies: the skipped files count too).
func filepathWalkSizes(t *testing.T, dir string, total *uint64) {
	t.Helper()
	err := filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			*total += uint64(fi.Size())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCloneRollsBack(t *testing.T) {
	m, fake, src := cloneTestSetup(t)

	// a failing step half way (the data disk's absolute backing inside the source cannot be renamed)
	fake.backing["userdata-qemu.img.qcow2"] = filepath.Join(src.Dir, "userdata-qemu.img")
	fake.rebaseCode = 1
	_, err := m.Clone(context.Background(), 0, CloneRequest{})
	if err == nil || !strings.Contains(err.Error(), "rebase") {
		t.Fatalf("rebase failure: %v", err)
	}
	nothingOf1(t, m, "rebase failed")
	if r := fake.ran("rebase"); len(r) != 1 || r[0][2] != "-b" || r[0][3] != "userdata-qemu.img" ||
		filepath.Dir(r[0][len(r[0])-1]) != avd.Dir(m.Root, 1) {
		t.Fatalf("rebase %v", r)
	}

	// canceled half way
	fake.rebaseCode = 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	_, err = m.Clone(ctx, 0, CloneRequest{Progress: func(Progress) {
		if calls++; calls == 1 {
			cancel()
		}
	}})
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("canceled: %v", err)
	}
	nothingOf1(t, m, "canceled")

}

func TestCloneBackings(t *testing.T) {
	m, fake, src := cloneTestSetup(t)
	outside := filepath.Join(t.TempDir(), "base.img")
	writeTestFile(t, outside, strings.Repeat("x", 4096))
	fake.backing["userdata-qemu.img.qcow2"] = strings.ToUpper(filepath.Join(src.Dir, "userdata-qemu.img")) // any case
	fake.backing["cache.img.qcow2"] = outside
	res, err := m.Clone(context.Background(), 0, CloneRequest{})
	if err != nil {
		t.Fatal(err)
	}
	dst := res.Instance.Path
	if r := fake.ran("rebase"); len(r) != 1 || !strings.EqualFold(r[0][3], "userdata-qemu.img") || r[0][len(r[0])-1] != filepath.Join(dst, "userdata-qemu.img.qcow2") {
		t.Errorf("rebase %v", r)
	}
	c := fake.ran("convert")
	if len(c) != 1 || c[0][len(c[0])-2] != filepath.Join(src.Dir, "cache.img.qcow2") || c[0][len(c[0])-1] != filepath.Join(dst, "cache.img.qcow2") {
		t.Errorf("convert %v", c)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "cache.img.qcow2")); string(b) != "flattened" {
		t.Errorf("flattened copy %q", b)
	}

	// internal snapshots in a disk: refused before anything is written
	fake.snapshots = map[string]bool{"userdata-qemu.img.qcow2": true}
	if _, err := m.Clone(context.Background(), 0, CloneRequest{}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("snapshots: %v", err)
	}
	if left := instanceLeftovers(m.Root, 2); len(left) != 0 {
		t.Errorf("snapshots: left %v", left)
	}
}

func TestCloneKeymapIsIndependent(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	ctx := context.Background()
	doc, err := keymap.Load(m.Root, 0)
	if err != nil {
		t.Fatal(err)
	}
	doc.ShowHints = true
	source, err := keymap.Save(ctx, m.Root, 0, doc.Revision, doc)
	if err != nil {
		t.Fatal(err)
	}
	clone, err := m.Clone(ctx, 0, CloneRequest{})
	if err != nil {
		t.Fatal(err)
	}
	index := clone.Instance.Index
	copyDoc, err := keymap.Load(m.Root, index)
	if err != nil || copyDoc.Revision != source.Revision || !copyDoc.ShowHints {
		t.Fatalf("copied keymap: %+v, %v", copyDoc, err)
	}
	copyDoc.ShowHints = false
	if _, err := keymap.Save(ctx, m.Root, index, copyDoc.Revision, copyDoc); err != nil {
		t.Fatal(err)
	}
	stillSource, err := keymap.Load(m.Root, 0)
	if err != nil || stillSource.Revision != source.Revision || !stillSource.ShowHints {
		t.Fatalf("editing the copy changed source: %+v, %v", stillSource, err)
	}
}
