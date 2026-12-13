//go:build windows

package emu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
)

// nextImage makes the API 37 system image directory avd.Create requires for a
// next instance.
func nextImage(t *testing.T, m *Manager, spec engine.Spec) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestCreateNextRunsSetup: a next create goes through the same setup as a
// classic one (boot, init, shutdown) now that B5 boots it. The boot itself is
// faked; afterBootNext is tested on its own (afterboot_next_test.go).
func TestCreateNextRunsSetup(t *testing.T) {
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
	nextImage(t, m, spec)

	var h createHooks
	h.start = func(m *Manager, _ context.Context, i int, _ StartOptions) (*StartResult, error) {
		// The one next step after the boot: Bluetooth off, recorded as initialized.
		if err := m.writeNextInitMeta(i, nil); err != nil {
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
		if err := m.writeNextInitMeta(i, nil); err != nil {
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

// TestRequireBootableEngine: the preview switch and the host gate the new
// engine's boot; an unknown engine never boots.
func TestRequireBootableEngine(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "1")
	in := &avd.Instance{Index: 1, Engine: engine.Next}
	if _, ok := engine.For(engine.Next); ok {
		if err := requireBootableEngine(in); err != nil {
			t.Errorf("next on a supported host: %v", err)
		}
	} else if err := requireBootableEngine(in); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("next on an unsupported host: %v", err)
	}
	t.Setenv(engine.PreviewEnv, "")
	if err := requireBootableEngine(in); errs.CodeOf(err) != errs.Unsupported ||
		!strings.Contains(err.Error(), "预览") {
		t.Errorf("preview off: %v", err)
	}
	if err := requireBootableEngine(&avd.Instance{Index: 1, Engine: engine.Kind("mystery")}); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("unknown engine: %v", err)
	}
	if err := requireBootableEngine(&avd.Instance{Index: 1}); err != nil {
		t.Errorf("classic: %v", err)
	}
}

// TestNextUnsupportedEntriesRefused: the execution bridge, Play Store and
// KernelSU stay refused for the new engine (the boot itself is B5's now).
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
	check("play store", m.PlayStoreCheck(i, "install"), "Google Play 商店")
	check("kernelsu", m.KernelSUCheck(i, "install"), "KernelSU")
}
