package emu

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
)

// The launch goes by the instance's modavd.toml (ModAVD/ModAVD#491): the default puts
// ANDROID_EMU_WHPX_KERNEL_IRQCHIP=2 into the emulator's environment, whpx_kernel_irqchip = "off" puts
// ANDROID_EMU_WHPX_KERNEL_IRQCHIP=0 into the emulator's environment and sync_io = false leaves out the two disk
// arguments; the variable set in modavd's own environment is inherited as it is and wins. Test root only.
func TestInstanceSettingsLaunchPlan(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, logx.Nop())
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	m.hostTimeZone = func() (string, error) { return "Asia/Shanghai", nil }
	t.Setenv(envSyncIO, "")
	t.Setenv(instsettings.IRQChipEnv, "")
	six := 6
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true, Index: &six}); err != nil {
		t.Fatal(err)
	}
	inst, err := m.instance(6)
	if err != nil {
		t.Fatal(err)
	}
	plan := func() (*launchPlan, []string) {
		t.Helper()
		s, _ := instsettings.Load(inst.Dir, os.Getenv)
		p, err := m.launchPlanFor(context.Background(), inst, s, 3072, false)
		if errs.CodeOf(err) == errs.Busy {
			t.Skipf("ports of instance 6 in use on this machine: %v", err)
		}
		if err != nil {
			t.Fatal(err)
		}
		return p, mustEmulatorEnv(t, m, engine.Classic, 6, r.ShaderCacheDir(), p.env...)
	}
	// the template: everything at its default
	p, env := plan()
	if !slices.Contains(p.args, "virtio-blk-pci.ioeventfd=off") {
		t.Errorf("default: no disk arguments: %v", p.args)
	}
	// auto: the local APIC goes to the hypervisor on Windows 10 too (ModAVD/ModAVD#487)
	if v, ok := lastEnv(env, instsettings.IRQChipEnv); !ok || v != "2" {
		t.Errorf("default: %q %v", v, ok)
	}

	writeTestFile(t, instsettings.Path(inst.Dir), "[emulator]\nwhpx_kernel_irqchip = \"off\"\nsync_io = false\n")
	p, env = plan()
	if slices.Contains(p.args, "virtio-blk-pci.ioeventfd=off") || strings.Contains(strings.Join(p.args, " "), "-acpitable") {
		t.Errorf("sync_io = false: %v", p.args)
	}
	if v, ok := lastEnv(env, instsettings.IRQChipEnv); !ok || v != "0" {
		t.Errorf("whpx_kernel_irqchip = off: %q %v", v, ok)
	}

	// the variable in modavd's environment: inherited, the file's value not added
	t.Setenv(instsettings.IRQChipEnv, "2")
	t.Setenv(envSyncIO, "on")
	p, env = plan()
	if slices.Contains(p.env, instsettings.IRQChipEnv+"=0") {
		t.Errorf("file value added over the variable: %v", p.env)
	}
	if v, ok := lastEnv(env, instsettings.IRQChipEnv); !ok || v != "2" {
		t.Errorf("inherited: %q %v", v, ok)
	}
	if !slices.Contains(p.args, "virtio-blk-pci.ioeventfd=off") {
		t.Errorf("%s=on over sync_io = false: %v", envSyncIO, p.args)
	}
}

// A settings file that cannot be replaced (read-only on Windows) is one warning: the start goes on with the file as
// it is and the switches it set (ModAVD/ModAVD#572).
func TestBootSettingsWriteFailure(t *testing.T) {
	for _, env := range []string{"MODAVD_DL_DISK", "MODAVD_RES_WATCH"} {
		t.Setenv(env, "")
	}
	dir := t.TempDir()
	c := &allLines{}
	m := &Manager{Log: logx.New(c.sink)}
	inst := &avd.Instance{Index: 5, Name: "mas_5", Dir: dir}
	text := "[guest]\nresource_watch = false\n"
	writeSettingsFile(t, dir, text)
	path := instsettings.Path(dir)
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o644) })
	s := m.bootSettings(inst)
	if !s.DownloadDisk || s.ResourceWatch {
		t.Fatalf("the file's switches not read: %+v", s)
	}
	logged := strings.Join(c.lines, "\n")
	if !strings.Contains(logged, "没能给设置文件") || !strings.Contains(logged, "这次照旧开机") {
		t.Errorf("log:\n%s", logged)
	}
	if b, _ := os.ReadFile(path); string(b) != text {
		t.Fatalf("file changed: %q", b)
	}
}

// The instance's modavd.toml (ModAVD/ModAVD#491) goes with the instance: create writes the template, a clone gets
// the source's file as it is, a delete takes it along. All on a test root (opsTestManager), never the real one.
func TestInstanceSettingsFileFollowsInstance(t *testing.T) {
	m, _, src := cloneTestSetup(t)
	b, err := os.ReadFile(instsettings.Path(src.Dir))
	if err != nil || string(b) != string(instsettings.Template(engine.Classic)) {
		t.Fatalf("create's template: %q, %v", b, err)
	}
	edited := "[guest]\ndownload_disk = false\n"
	writeTestFile(t, instsettings.Path(src.Dir), edited)
	spec, _ := engine.For(engine.Classic)
	files, _, err := m.clonePlan(context.Background(), src.Dir, spec, "")
	if err != nil {
		t.Fatal(err)
	}
	planned := false
	for _, f := range files {
		planned = planned || strings.EqualFold(f.rel, instsettings.FileName)
	}
	if !planned {
		t.Fatalf("%s not in the clone plan: %+v", instsettings.FileName, files)
	}
	// the clone takes the first index whose ports are free on this computer, not always 1
	res, err := m.Clone(context.Background(), 0, CloneRequest{Title: "副本"})
	if err != nil {
		t.Fatal(err)
	}
	dst := res.Instance.Index
	if b, err := os.ReadFile(instsettings.Path(avd.Dir(m.Root, dst))); err != nil || string(b) != edited {
		t.Fatalf("clone's file: %q, %v", b, err)
	}
	if _, err := m.Delete(context.Background(), dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(instsettings.Path(avd.Dir(m.Root, dst))); !os.IsNotExist(err) {
		t.Fatalf("left after delete: %v", err)
	}
	if b, _ := os.ReadFile(instsettings.Path(src.Dir)); string(b) != edited {
		t.Fatalf("source changed: %q", b)
	}
}
