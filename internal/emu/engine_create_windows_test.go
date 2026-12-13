//go:build windows

package emu

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// TestCreateNextStopsAtFiles: a next create writes the files and returns an
// instance that is not created yet (waiting for its init): B2 does no setup
// boot (B4/B5 do), so it reuses a classic interrupted create's state. The
// preview switch gates it before anything is written, and the API 37 image
// has to be there.
func TestCreateNextStopsAtFiles(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()

	t.Setenv(engine.PreviewEnv, "")
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("preview off: %v", err)
	}

	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("image missing: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, m.Root, spec)

	info, err := m.Create(ctx, CreateRequest{Engine: engine.Next})
	if err != nil {
		t.Fatal(err)
	}
	if info.Engine != "next" || info.Status != StatusCreateFailed || info.Creation != creationFailed ||
		info.Initialized || !strings.Contains(info.CreationError, "这个版本还不能初始化新引擎的实例") {
		t.Fatalf("info = %+v, want a next instance waiting for its init", info)
	}
	if info.Config.MemoryMB != 6144 {
		t.Errorf("memory = %d", info.Config.MemoryMB)
	}
	if info.Config.DataDiskMode != avd.DataDiskManual {
		t.Errorf("data disk mode = %q, want a fixed disk", info.Config.DataDiskMode)
	}
	if c := info.EngineCaps; c == nil || !c.Known || c.Bridge || c.PlayStore || c.KernelSU || c.GuestLibPatches ||
		c.Disk.Compact || c.Disk.Grow || c.Keymap {
		t.Errorf("engine caps = %+v, want the new engine's (no optional feature)", c)
	}
	entries, err := os.ReadDir(info.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "userdata") {
			t.Errorf("create made a data disk file %s; the engine makes it at its first boot", e.Name())
		}
	}
	meta := m.Root.InstanceMeta(info.Index)
	if v, _ := meta.Get("creationState").Str(); v != creationFailed {
		t.Errorf("creationState = %q, want %q", v, creationFailed)
	}
	if v, _ := meta.Get(avd.DataDiskModeKey).Str(); v != avd.DataDiskManual {
		t.Errorf("dataDiskMode = %q, want %q", v, avd.DataDiskManual)
	}
	if v, _ := meta.Get("engine").Str(); v != "next" {
		t.Errorf("engine key = %q", v)
	}
}

// TestNextBootEntriesRefused: until B4/B5, every entry that would boot (or
// prepare a boot of) a next instance refuses before touching a file, overlay,
// setting or marker: start, create --resume, the bridge (install / uninstall /
// verify / restore) and the Play Store / KernelSU entries.
func TestNextBootEntriesRefused(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, m.Root, spec)
	created, err := m.Create(ctx, CreateRequest{Engine: engine.Next})
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	metaBefore, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	lockKinds := []string{"start", "stop", "bridge"}
	locksBefore := map[string]bool{}
	for _, kind := range lockKinds {
		locksBefore[kind] = fileOrDirExists(m.lockPath(i, kind))
	}
	check := func(name string, err error, want string) {
		t.Helper()
		if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want Unsupported with %q", name, err, want)
		}
	}

	_, err = m.Start(ctx, i, StartOptions{})
	check("start", err, "这个版本还不能开新引擎的实例")
	for _, kind := range lockKinds {
		if got := fileOrDirExists(m.lockPath(i, kind)); got != locksBefore[kind] {
			t.Errorf("start changed the %s lock (before %v, after %v)", kind, locksBefore[kind], got)
		}
	}

	idx := i
	_, err = m.Create(ctx, CreateRequest{Engine: engine.Next, Index: &idx, Resume: true})
	check("create --resume", err, "这个版本还不能初始化新引擎的实例")

	for _, action := range []string{"install", "uninstall", "verify", "restore"} {
		_, err := m.Bridge(ctx, i, action)
		check("bridge "+action, err, "新引擎第一版不支持执行桥")
	}
	if fileOrDirExists(bridgeMarker(m.Root, i)) {
		t.Error("bridge wrote its boot marker")
	}
	if m.Root.InstanceMeta(i).Has(bridgeMetaKey) {
		t.Error("bridge wrote its setting")
	}

	check("play store", m.PlayStoreCheck(i, "install"), "Google Play 商店")
	check("kernelsu", m.KernelSUCheck(i, "install"), "KernelSU")

	metaAfter, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(metaAfter) != string(metaBefore) {
		t.Errorf("metadata changed:\n got %s\nwant %s", metaAfter, metaBefore)
	}
}

// TestInvalidEngineEntriesRefused: instances.<i>.engine that is there but not a
// string is "engine unclear", not classic. The instance is still listed (engine
// reported as unknown), but create --resume and start refuse it before a boot,
// a lock or a metadata write.
func TestInvalidEngineEntriesRefused(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	created, err := m.Create(ctx, CreateRequest{filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	// An instance waiting for its init (what a create that stopped half way
	// leaves) whose engine field was corrupted to a number.
	if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(root.InstanceEngineKey, jsonord.NewInt(1))
		meta.Set("creationState", jsonord.NewString(creationFailed))
		meta.Set("creationError", jsonord.NewString("test: waiting for init"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	metaBefore, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	locksBefore := map[string]bool{}
	for _, kind := range []string{"create", "start", "stop", "bridge"} {
		locksBefore[kind] = fileOrDirExists(m.lockPath(i, kind))
	}
	h := &createHooks{}
	h.install(t)

	idx := i
	_, err = m.Create(ctx, CreateRequest{Index: &idx, Resume: true})
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "引擎不明") {
		t.Fatalf("create --resume: %v, want Unsupported saying the engine is unclear", err)
	}
	if len(h.order) != 0 {
		t.Errorf("create --resume ran a boot: %v", h.order)
	}
	_, err = m.Start(ctx, i, StartOptions{})
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "引擎不明") {
		t.Fatalf("start: %v, want Unsupported saying the engine is unclear", err)
	}
	// The disk entries share the same check, before the overlay is looked at.
	if _, err := m.DiskInfo(ctx, i); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "引擎不明") {
		t.Errorf("disk info: %v, want Unsupported saying the engine is unclear", err)
	}
	for kind, before := range locksBefore {
		if got := fileOrDirExists(m.lockPath(i, kind)); got != before {
			t.Errorf("the %s lock changed (before %v, after %v)", kind, before, got)
		}
	}
	metaAfter, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(metaAfter) != string(metaBefore) {
		t.Errorf("metadata changed:\n got %s\nwant %s", metaAfter, metaBefore)
	}

	list, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got *InstanceInfo
	for k := range list.Instances {
		if list.Instances[k].Index == i {
			got = &list.Instances[k]
		}
	}
	if got == nil {
		t.Fatalf("instance %d is not listed", i)
	}
	if got.Engine != string(engine.Unknown) {
		t.Errorf("listed engine = %q, want %q (never classic)", got.Engine, engine.Unknown)
	}
	if c := got.EngineCaps; c == nil || c.Known || c.Bridge || c.PlayStore || c.KernelSU || c.Disk.Compact {
		t.Errorf("listed engine caps = %+v, want an unclear engine with nothing", c)
	}
}

// TestRootInfoEngines: the create form's engine list is there only with the
// preview switch on, and only where this host can run the engine.
func TestRootInfoEngines(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	t.Setenv(engine.PreviewEnv, "")
	if got := m.RootInfo().Engines; got != nil {
		t.Errorf("preview off: Engines = %+v, want none", got)
	}
	t.Setenv(engine.PreviewEnv, "1")
	info := m.RootInfo()
	if !info.PreviewEngines {
		t.Fatal("preview on: PreviewEngines is false")
	}
	_, hostOK := engine.For(engine.Next)
	if !hostOK {
		if info.Engines != nil {
			t.Errorf("host cannot run the new engine: Engines = %+v, want none", info.Engines)
		}
		return
	}
	if len(info.Engines) != 1 || info.Engines[0].Kind != string(engine.Next) {
		t.Fatalf("Engines = %+v, want the new engine", info.Engines)
	}
	if c := info.Engines[0].EngineCaps; !c.Known || c.Bridge || !slices.Equal(c.MemoryChoices, []int{3072, 4096, 6144}) {
		t.Errorf("new engine option = %+v", c)
	}
}
