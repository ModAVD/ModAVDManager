//go:build windows

package emu

import (
	"context"
	"encoding/json"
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

// nextImage makes what avd.Create requires for a next instance: the API 37
// system image directory, and the engine's launcher, qemu, properties and
// marker (writeNextEngine, B3's check reads them).
func nextImage(t *testing.T, m *Manager, spec engine.Spec) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, m.Root, spec)
}

// TestCreateNextRunsSetup: a next create goes through the same setup as a
// classic one (boot, init, shutdown) now that B5 boots it. The boot itself is
// faked; afterBootNext is tested on its own (afterboot_next_test.go).
func TestCreateNextRunsSetup(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()

	t.Setenv(engine.PreviewEnv, "")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("image missing: %v", err)
	}
	nextImage(t, m, spec)

	var h createHooks
	h.start = func(m *Manager, _ context.Context, i int, _ StartOptions) (*StartResult, error) {
		// The one next step after the boot: recorded as initialized.
		if err := m.writeInitMeta(i, true, "", "", false, "host", nil); err != nil {
			return nil, err
		}
		return &StartResult{LogFile: `D:\r\logs\mas_1-next.log`}, nil
	}
	h.install(t)
	createCheck = (*Manager).checkCreated // the next setup's own check

	info, err := m.Create(ctx, CreateRequest{Engine: engine.Next})
	if err != nil {
		t.Fatal(err)
	}
	if info.Engine != "next" || info.Status != StatusOffline || info.Creation != "" || !info.Initialized {
		t.Fatalf("info = %+v, want a next instance set up and stopped", info)
	}
	if h.stopped != 1 {
		t.Errorf("the setup shut down %d times, want 1", h.stopped)
	}
	if len(h.opts) != 1 || !h.opts[0].creating {
		t.Fatalf("setup boot options %+v", h.opts)
	}
	if meta := m.Root.InstanceMeta(info.Index); meta == nil || meta.Get("creationState") != nil ||
		meta.Get("creationError") != nil {
		t.Fatal("creation keys left in mas-avd.json")
	}
	if v, _ := m.Root.InstanceMeta(info.Index).Get("engine").Str(); v != "next" {
		t.Errorf("engine key = %q", v)
	}
	if c := info.EngineCaps; c == nil || !c.Known || c.Bridge || c.PlayStore || !info.PlayStore || c.KernelSU || c.GuestLibPatches ||
		!c.AppProxy || !c.ProxyNextBoot || !c.AppKeepalive || !c.Diagnostics || c.GLES32 || c.Keymap || !c.Clone ||
		!c.Disk.Info || !c.Disk.Compact || !c.Disk.Trim || !c.Disk.DownloadDisk || !c.Disk.Grow {
		t.Errorf("engine caps = %+v, want the new engine's", c)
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
}

func TestNextCustomResources(t *testing.T) {
	m, _ := opsTestManager(t)
	spec, _ := engine.For(engine.Next)
	nextImage(t, m, spec)
	mb, cpu, fps := 1537, 3, 200
	ctx := t.Context()
	created, err := m.Create(ctx, CreateRequest{Engine: engine.Next, filesOnly: true, MemoryMB: &mb, CPU: &cpu, FPS: &fps})
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	if c := created.Config; c.CPU != cpu || c.MemoryMB != mb || c.FPS != fps {
		t.Fatalf("created: %+v", c)
	}
	check := func(want string) {
		t.Helper()
		in, err := avd.Get(m.Root, i)
		if err != nil {
			t.Fatal(err)
		}
		boot := avd.MemoryFor(m.Root, i)
		err = in.CheckNextResources(boot)
		cores, ok := in.CPU()
		if err != nil || boot != mb || in.Config.Value("hw.ramSize") != want || !ok || cores != cpu || in.FPS() != fps {
			t.Fatalf("boot %d/%v, cfg %v", boot, err, in.Config)
		}
		args, err := launchArgsFor(engine.Next, in, 20000, boot, launchOptions{gpuMode: "host"})
		if err != nil || !strings.Contains(strings.Join(args, " "), "-memory "+want+" -lowram") {
			t.Fatalf("launch args: %v/%v", args, err)
		}
	}
	check("1537")
	mb, cpu, fps = 3585, 5, 500
	up, err := m.Update(ctx, i, UpdateRequest{MemoryMB: &mb, CPU: &cpu, FPS: &fps})
	if err != nil || up.Instance.Config.CPU != cpu || up.Instance.Config.MemoryMB != mb || up.Instance.Config.FPS != fps || len(up.Warnings) > 0 {
		t.Fatalf("update: %+v/%v", up, err)
	}
	bad := 6145
	if _, err := m.Update(ctx, i, UpdateRequest{MemoryMB: &bad}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("above engine limit: %v", err)
	}
	check("3585")
}

func TestNextInvalidFPSStatusRepair(t *testing.T) {
	m, _ := opsTestManager(t)
	spec, _ := engine.For(engine.Next)
	nextImage(t, m, spec)
	ctx := t.Context()
	created, err := m.Create(ctx, CreateRequest{Engine: engine.Next, filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	path := avd.ConfigPath(m.Root, created.Index)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(data), "hw.lcd.vsync=60", "hw.lcd.vsync=bad", 1)
	if broken == string(data) {
		t.Fatal("missing fixture rate")
	}
	if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := m.Info(ctx, created.Index)
	if err != nil {
		t.Fatal(err)
	}
	marshalConfig := func(c InstanceConfig) string {
		t.Helper()
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if raw := marshalConfig(info.Config); !strings.Contains(raw, `"fps":60`) || !strings.Contains(raw, `"fps_invalid":true`) {
		t.Fatalf("settings readback did not mark the bad saved rate: %s", raw)
	}
	fps := 60
	updated, err := m.Update(ctx, created.Index, UpdateRequest{FPS: &fps})
	if err != nil {
		t.Fatal(err)
	}
	if raw := marshalConfig(updated.Instance.Config); !strings.Contains(raw, `"fps":60`) || strings.Contains(raw, `"fps_invalid"`) {
		t.Fatalf("settings returned invalid after save: %s", raw)
	}
}

// TestCreateNextResume: a failed next setup leaves create_failed, and
// create --resume runs it again (the B2 transitional refusal is gone).
func TestCreateNextResume(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	nextImage(t, m, spec)

	var h createHooks
	h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return &StartResult{LogFile: `D:\r\logs\mas_1-next.log`}, nil
	}
	h.check = errs.New(errs.NotReady, "没做完：首次初始化")
	h.install(t)

	i := 6
	_, err := m.Create(ctx, CreateRequest{Engine: engine.Next, Index: &i})
	if err == nil || !strings.Contains(err.Error(), "新建失败") {
		t.Fatalf("the setup should have failed: %v", err)
	}
	early, infoErr := m.Info(ctx, i)
	if infoErr != nil || early.Creation != creationFailed || early.Status != StatusCreateFailed {
		t.Fatalf("after the failure: %+v, %v", early, infoErr)
	}

	h.check = nil
	h.start = func(m *Manager, _ context.Context, i int, _ StartOptions) (*StartResult, error) {
		if err := m.writeInitMeta(i, true, "", "", false, "host", nil); err != nil {
			return nil, err
		}
		return &StartResult{LogFile: `D:\r\logs\mas_1-next2.log`}, nil
	}
	done, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if done.Status != StatusOffline || done.Creation != "" || !done.Initialized {
		t.Fatalf("after resume: %+v", done)
	}
}

// TestRequireBootableEngine: the host gates the new engine's boot (the preview
// variable does not); an unknown engine never boots.
func TestRequireBootableEngine(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "")
	in := &avd.Instance{Index: 1, Engine: engine.Next}
	if _, ok := engine.For(engine.Next); ok {
		if err := requireBootableEngine(in); err != nil {
			t.Errorf("next on a supported host: %v", err)
		}
	} else if err := requireBootableEngine(in); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("next on an unsupported host: %v", err)
	}
	t.Setenv(engine.PreviewEnv, "1")
	if _, ok := engine.For(engine.Next); ok {
		if err := requireBootableEngine(in); err != nil {
			t.Errorf("next with the preview variable: %v", err)
		}
	}
	if err := requireBootableEngine(&avd.Instance{Index: 1, Engine: engine.Kind("mystery")}); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("unknown engine: %v", err)
	}
	if err := requireBootableEngine(&avd.Instance{Index: 1}); err != nil {
		t.Errorf("classic: %v", err)
	}
}

// TestNextUnsupportedEntriesRefused: the execution bridge,
// classic KernelSU installation and GLES 3.2 stay
// refused for the new engine (the boot itself is B5's now).
func TestNextUnsupportedEntriesRefused(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	nextImage(t, m, spec)
	created, err := m.Create(ctx, CreateRequest{Engine: engine.Next, filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	i := created.Index
	check := func(name string, err error, want string) {
		t.Helper()
		if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want Unsupported with %q", name, err, want)
		}
	}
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
	check("kernelsu", m.KernelSUCheck(i, "install"), "KernelSU")

	// GLES 3.2 names the engine, not the missing bridge.
	metaBefore, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	entriesBefore, err := os.ReadDir(created.Path)
	if err != nil {
		t.Fatal(err)
	}
	glesErr := m.GLES32Check(i, "on")
	check("gles32", glesErr, "新引擎第一版不支持报告 GLES 3.2")
	if strings.Contains(glesErr.Error(), "执行桥") {
		t.Errorf("gles32 names the bridge, not the engine: %v", glesErr)
	}
	metaAfter, err := os.ReadFile(m.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(metaAfter) != string(metaBefore) {
		t.Errorf("metadata changed:\n got %s\nwant %s", metaAfter, metaBefore)
	}
	entriesAfter, err := os.ReadDir(created.Path)
	if err != nil {
		t.Fatal(err)
	}
	names := func(entries []os.DirEntry) []string {
		out := make([]string, len(entries))
		for k, e := range entries {
			out[k] = e.Name()
		}
		return out
	}
	if !slices.Equal(names(entriesAfter), names(entriesBefore)) {
		t.Errorf("instance folder changed: %v -> %v", names(entriesBefore), names(entriesAfter))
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

// TestRootInfoEngines: the create form's engine list is there without any
// preview variable where this host can run the engine, and the preview
// variable changes nothing.
func TestRootInfoEngines(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	t.Setenv(engine.PreviewEnv, "")
	info := m.RootInfo()
	if !info.PreviewEngines {
		t.Fatal("PreviewEngines is false")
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
	if c := info.Engines[0].EngineCaps; !c.Known || c.Bridge || c.MinMemoryMB != 1024 || c.MaxMemoryMB != 6144 || c.MinCPU != 1 || c.MaxCPU != 6 || c.MinFPS != 15 || c.MaxFPS != 500 || !slices.Equal(c.FPSChoices, engine.NextFPSChoices) || c.DefaultCPU != 6 || c.DefaultFPS != 60 || !slices.Equal(c.CPUChoices, []int{1, 2, 4, 6}) || !slices.Equal(c.MemoryChoices, []int{1024, 1536, 2048, 3072, 4096, 6144}) {
		t.Errorf("new engine option = %+v", c)
	}
	t.Setenv(engine.PreviewEnv, "1")
	if again := m.RootInfo(); len(again.Engines) != len(info.Engines) || again.PreviewEngines != info.PreviewEngines {
		t.Errorf("preview variable changed the engine list: %+v -> %+v", info, again)
	}
}
