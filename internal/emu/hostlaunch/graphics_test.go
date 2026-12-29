package hostlaunch

import (
	"os"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/instsettings"
)

const (
	writebackArg = "sysctl.vm.dirty_expire_centisecs=200 sysctl.vm.dirty_writeback_centisecs=100"
	nextTail     = "-memory 4096 -no-boot-anim -no-metrics -no-netsim -no-window -show-kernel -share-vid " +
		"-feature -QuickbootFileBacked -feature VulkanBatchedDescriptorSetUpdate -feature -WiFiPacketStream " +
		"-feature -BluetoothEmulation -feature -Uwb -renderer-features VulkanAllocateUncachedHostVisibleAsCached:enabled;" +
		"VulkanAstcEmulation:enabled;VulkanEtc2Emulation:enabled"
	nextHead = "-avd mas_1 -no-snapshot -gpu host -ports 23010,23011 -grpc 23012 -grpc-use-token "
)

// TestNextArgsWithoutAGraphicsChoice: an instance nobody chose a backend for starts exactly as it did before there was
// a choice, on every platform.
func TestNextArgsWithoutAGraphicsChoice(t *testing.T) {
	for _, tc := range []struct {
		name    string
		process engine.ProcessModel
		ramdisk string
		want    string
	}{
		{"linux", engine.LinuxNextProcess, "", nextHead + "-append " + writebackArg + " -no-audio " + nextTail + " -no-qt"},
		{"linux with KernelSU", engine.LinuxNextProcess, "ksu.img",
			nextHead + "-append " + writebackArg + " -ramdisk ksu.img -no-audio " + nextTail + " -no-qt"},
		{"windows", engine.WindowsNextProcess, "ksu.img",
			nextHead + "-append " + writebackArg + " tsc=nowatchdog -ramdisk ksu.img -no-audio " + nextTail},
		{"macos", engine.DarwinNextProcess, "", "-avd mas_1 -no-snapshot -no-window -memory 4096 -ports 23010,23011 -grpc 23012 " +
			"-grpc-use-token -accel on -gpu host -no-netsim -no-metrics -no-audio"},
	} {
		args, err := nextArgsFor(tc.process, "mas_1", 23010, 4096, ArgsOptions{GPUMode: "host", NextPlay: true, NextRamdisk: tc.ramdisk})
		if got := strings.Join(args, " "); err != nil || got != tc.want {
			t.Errorf("%s: %v\n got %s\nwant %s", tc.name, err, got, tc.want)
		}
	}
}

func TestNextArgsWithAGraphicsChoice(t *testing.T) {
	o := ArgsOptions{GPUMode: "host", NextPlay: true, NextRamdisk: "ksu.img", NextDeviceProfile: "pixel-8"}
	plain, err := nextArgsFor(engine.LinuxNextProcess, "mas_1", 23010, 4096, o)
	if err != nil {
		t.Fatal(err)
	}
	o.NextGraphics = engine.GraphicsOpenGL
	opengl, err := nextArgsFor(engine.LinuxNextProcess, "mas_1", 23010, 4096, o)
	want := slices.Clone(plain)
	want[slices.Index(want, "-append")+1] = writebackArg + " " + avd.OpenGLBootArg + " modavd.model=pixel-8"
	want[slices.Index(want, "-renderer-features")+1] += ";GuestVulkanOnly:disabled"
	if err != nil || !slices.Equal(opengl, want) {
		t.Errorf("opengl: %v\n got %q\nwant %q", err, opengl, want)
	}
	o.NextGraphics = engine.GraphicsVulkan
	vulkan, err := nextArgsFor(engine.LinuxNextProcess, "mas_1", 23010, 4096, o)
	want = slices.Insert(slices.Clone(plain), slices.Index(plain, "-ramdisk")+2, "-feature", "GuestAngle,Vulkan")
	if err != nil || !slices.Equal(vulkan, want) {
		t.Errorf("vulkan: %v\n got %q\nwant %q", err, vulkan, want)
	}
}

// TestRenderModesAreWhatStarts: what engine_caps.render_modes declares is what a start accepts.
func TestRenderModesAreWhatStarts(t *testing.T) {
	in := &avd.Instance{Engine: engine.Next, Config: avd.NewIni()}
	for _, process := range []engine.ProcessModel{engine.WindowsNextProcess, engine.LinuxNextProcess, engine.DarwinNextProcess} {
		for _, mode := range []string{engine.RenderHardware, engine.RenderSoftware} {
			o := ArgsOptions{GPUMode: in.GPUMode(settingsWith(t, "[emulator]\nnext_render_mode = \""+mode+"\"\n")), NextPlay: true}
			_, err := nextArgsFor(process, "mas_1", 23010, 4096, o)
			if declared := slices.Contains(engine.RenderModes(process), mode); declared != (err == nil) {
				t.Errorf("process %d, %s: declared %t, start says %v", process, mode, declared, err)
			}
		}
	}
}

func settingsWith(t *testing.T, toml string) instsettings.Settings {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(instsettings.Path(dir), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	s, warnings := instsettings.Load(dir, nil)
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
	return s
}
