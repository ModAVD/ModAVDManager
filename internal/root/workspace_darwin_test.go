//go:build darwin && arm64 && cgo

package root

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceRuntime(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "安卓 35")
	if err := os.MkdirAll(filepath.Join(dir, SDKDir), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := OpenWorkspaceDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(r.MetadataPath(), `{"portBase":21100,"adbServerPort":21150,"scriptAdbServerPort":21149,"shareDefaultAdbServer":true}`)
	payload, id := t.TempDir(), strings.Repeat("c", 64)
	core := filepath.Join(payload, "emulator")
	for _, name := range keyFiles["emulator"] {
		write(filepath.Join(core, name), "fixture")
	}
	if err := os.Chmod(filepath.Join(core, "qemu-img"), 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(core, "source.properties"), "Pkg.Revision=37.3.10\n")

	bound, err := r.WithProgram("work", id, payload)
	if err != nil {
		t.Fatal(err)
	}
	if r.WorkspaceID() != "" || r.CoreDir() != filepath.Join(r.SDK(), "emulator") || !r.ShareDefaultAdbServer() {
		t.Fatal("bound the original root")
	}
	write(r.MetadataPath(), `{"sdkRoot":"other","adbServerPort":22250}`)
	launch, err := bound.LaunchRuntime()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := launch.RuntimeConfig()
	if err != nil || cfg.SDKRoot != "" || cfg.PortBase != 21100 || cfg.AdbServerPort != 21150 {
		t.Fatalf("runtime changed: %+v, %v", cfg, err)
	}
	p := CurrentPlatform()
	if launch.WorkspaceID() != "work" || launch.CoreID() != id || launch.CoreDir() != core || launch.EngineEmulatorDir() != filepath.Join(payload, NextEngineDir) ||
		launch.RuntimeSDK() != r.SDK() || launch.ShareDefaultAdbServer() || !launch.EmulatorPresent() ||
		launch.EmulatorExe() != filepath.Join(core, p.Emulator) || launch.EmulatorVersion() != "37.3.10" ||
		launch.QemuHeadlessExe() != filepath.Join(core, "qemu", p.QemuDir, p.QEMUHeadless) ||
		launch.AdbExe() != filepath.Join(r.SDK(), "platform-tools", p.ADB) {
		t.Fatal("lost core or SDK routing")
	}
	if path, err := launch.QemuImgExe(); err != nil || path != filepath.Join(core, "qemu-img") {
		t.Fatal(path, err)
	}
	cfg.SDKRoot = core
	if _, err = launch.WithRuntime(cfg); err == nil {
		t.Fatal("accepted SDK override on a workspace")
	}
	if _, err = bound.WithProgram("two", id, core); err == nil {
		t.Fatal("rebound an existing workspace")
	}
	if _, err = r.WithProgram("two", id, core); err == nil {
		t.Fatal("accepted portable SDK override")
	}
}

func TestWorkspaceBindingRejectsAmbiguousPaths(t *testing.T) {
	r, err := OpenWorkspaceDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"relative", "/", r.Dir + "/..", r.Dir + "/trailing /child", r.Dir + "/ leading/child", r.Dir + "/trailing ", r.Dir + "/line\nbreak", r.Dir + "/\xff"} {
		if ValidWorkspacePath(bad) {
			t.Errorf("accepted path %q", bad)
		}
	}
	if err := os.Mkdir(r.SDK(), 0700); err != nil {
		t.Fatal(err)
	}
	core, id := t.TempDir(), strings.Repeat("a", 64)
	if _, err := r.WithProgram("work", "bad", core); err == nil {
		t.Fatal("accepted invalid core ID")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(core, link); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenWorkspaceDir(link); err == nil {
		t.Fatal("accepted a linked workspace root")
	}
	if _, err := r.WithProgram("work", id, link); err == nil {
		t.Fatal("accepted linked core")
	}
	if err := os.Symlink(core, filepath.Join(r.SDK(), "emulator")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.WithProgram("work", id, core); err == nil {
		t.Fatal("accepted portable core in workspace")
	}
}
