//go:build windows

package hostlaunch

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
)

// The new engine's argument lists, recorded at the commit this test was added.
// They are the verified boot command: only its own switches, never a classic
// one (no -qemu, no snapshot switch). -share-vid is the new engine's own: its console cannot start the screenshot shared memory on demand.
var (
	nextGoldenDefault = []string{"-avd", "mas_3", "-no-snapshot", "-gpu", "host", "-ports", "20030,20031",
		"-grpc", "20032", "-grpc-use-token", "-append", "tsc=nowatchdog",
		"-memory", "6144", "-no-boot-anim", "-no-metrics", "-no-netsim", "-no-window", "-show-kernel", "-share-vid",
		"-feature", "-QuickbootFileBacked", "-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream", "-feature", "-BluetoothEmulation", "-feature", "-Uwb",
		"-renderer-features", nextRendererFeatures}
	nextGoldenLowRAMNoSound = []string{"-avd", "mas_0", "-no-snapshot", "-gpu", "host", "-ports", "20000,20001",
		"-grpc", "20002", "-grpc-use-token", "-append", "tsc=nowatchdog",
		"-no-audio", "-memory", "3072", "-lowram", "-no-boot-anim", "-no-metrics", "-no-netsim", "-no-window", "-show-kernel", "-share-vid",
		"-feature", "-QuickbootFileBacked", "-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream", "-feature", "-BluetoothEmulation", "-feature", "-Uwb",
		"-renderer-features", nextRendererFeatures}
)

// TestNextLaunchArgsGolden: the new engine's complete argument lists for
// typical inputs. A requested window changes nothing (the engine is always
// -no-window; the manager's window program is B6), and the engine has
// no -qemu passthrough without the Win32 balloon patch.
func TestNextLaunchArgsGolden(t *testing.T) {
	for _, c := range []struct {
		name    string
		avdName string
		console int
		memory  int
		o       ArgsOptions
		extra   []string
		want    []string
	}{
		{"default (Sound on, 6144)", "mas_3", 20030, 6144, ArgsOptions{GPUMode: "host", Sound: true}, nil, nextGoldenDefault},
		{"3072 without Sound", "mas_0", 20000, 3072, ArgsOptions{GPUMode: "host"}, nil, nextGoldenLowRAMNoSound},
		{"window requested", "mas_3", 20030, 6144, ArgsOptions{GPUMode: "host", Sound: true}, nil, nextGoldenDefault},
		{"arbitrary qemu extra ignored", "mas_3", 20030, 6144,
			ArgsOptions{GPUMode: "host", Sound: true}, []string{"-global", "virtio-blk-pci.ioeventfd=off"}, nextGoldenDefault},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := NextArgs(c.avdName, c.console, c.memory, c.o, c.extra...)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("changed:\n got %q\nwant %q", got, c.want)
			}
		})
	}
}

// TestNextLaunchArgsTSC: every Windows boot tells the guest kernel to leave the TSC alone, on a Play image after its other
// boot parameters and in the same value (ModAVD/ModAVD#821). Linux gets tsc=reliable from the launcher and the Mac
// guest is arm64: neither gets it from us.
func TestNextLaunchArgsTSC(t *testing.T) {
	for _, c := range []struct {
		name    string
		process engine.ProcessModel
		o       ArgsOptions
		want    []string // the -append values
	}{
		{"Windows", engine.WindowsNextProcess, ArgsOptions{GPUMode: "host"}, []string{"tsc=nowatchdog"}},
		{"Windows Play", engine.WindowsNextProcess, ArgsOptions{GPUMode: "host", NextPlay: true},
			[]string{"sysctl.vm.dirty_expire_centisecs=200 sysctl.vm.dirty_writeback_centisecs=100 tsc=nowatchdog"}},
		{"Linux", engine.LinuxNextProcess, ArgsOptions{GPUMode: "host"}, nil},
		{"Linux Play", engine.LinuxNextProcess, ArgsOptions{GPUMode: "host", NextPlay: true},
			[]string{"sysctl.vm.dirty_expire_centisecs=200 sysctl.vm.dirty_writeback_centisecs=100"}},
		{"Mac", engine.DarwinNextProcess, ArgsOptions{GPUMode: "host"}, nil},
	} {
		args, err := nextArgsFor(c.process, "mas_3", 20030, 6144, c.o)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		var got []string
		for k, a := range args {
			if a == "-append" {
				got = append(got, args[k+1])
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: -append %q, want %q", c.name, got, c.want)
		}
	}
}

func TestNextLaunchArgsRules(t *testing.T) {
	args := func(memory int, o ArgsOptions) []string {
		t.Helper()
		got, err := NextArgs("mas_3", 20030, memory, o)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// -no-window always, also when the caller asks for a window.
	if got := args(6144, ArgsOptions{GPUMode: "host", Headless: false}); !slices.Contains(got, "-no-window") {
		t.Errorf("window requested but no -no-window: %q", got)
	}
	// -share-vid always: the new engine's console has no command to start the
	// screenshot shared memory later.
	if got := args(6144, ArgsOptions{GPUMode: "host"}); !slices.Contains(got, "-share-vid") {
		t.Errorf("no -share-vid: %q", got)
	}
	// 4096 is not below the threshold; 3072 is.
	if got := args(4096, ArgsOptions{GPUMode: "host"}); slices.Contains(got, "-lowram") {
		t.Errorf("4096 got -lowram: %q", got)
	}
	if got := args(3072, ArgsOptions{GPUMode: "host"}); !slices.Contains(got, "-lowram") {
		t.Errorf("3072 without -lowram: %q", got)
	}
	// Sound on adds no Sound argument at all; off adds -no-audio (never -audio none).
	if got := args(6144, ArgsOptions{GPUMode: "host", Sound: true}); slices.Contains(got, "-no-audio") ||
		slices.Contains(got, "-audio") || slices.Contains(got, "none") {
		t.Errorf("Sound on has a Sound argument: %q", got)
	}
	if got := args(6144, ArgsOptions{GPUMode: "host"}); !slices.Contains(got, "-no-audio") || slices.Contains(got, "-audio") {
		t.Errorf("Sound off: %q", got)
	}
	// the renderer features are one argument, with ';' inside.
	got := args(6144, ArgsOptions{GPUMode: "host"})
	k := slices.Index(got, "-renderer-features")
	if k < 0 || k+1 >= len(got) || got[k+1] != nextRendererFeatures ||
		strings.Count(got[k+1], ";") != 2 || !strings.Contains(got[k+1], "VulkanAstcEmulation:enabled") {
		t.Errorf("renderer features: %q", got)
	}
	// every -feature is its own pair.
	for j := 0; j+1 < len(got); j++ {
		if got[j] == "-feature" && strings.HasPrefix(got[j+1], "-feature") {
			t.Errorf("two features in one argument at %d: %q", j, got)
		}
	}
	// software rendering reaches the launcher as exactly one -gpu software.
	got = args(6144, ArgsOptions{GPUMode: "software"})
	var gpuAt []int
	for j, a := range got {
		if a == "-gpu" {
			gpuAt = append(gpuAt, j)
		}
	}
	if len(gpuAt) != 1 || gpuAt[0]+1 >= len(got) || got[gpuAt[0]+1] != "software" {
		t.Errorf("software rendering: %q", got)
	}
}

// TestNextGPU: hardware rendering is host, software rendering is software;
// auto and everything else is refused, not guessed.
func TestNextGPU(t *testing.T) {
	for _, c := range []struct {
		mode string
		want string // "" is a refusal
	}{
		{"host", "host"},
		{"HOST", "host"},
		{" host ", "host"},
		{"software", "software"},
		{"Software", "software"},
		{"", ""},
		{"swiftshader", ""},
		{"swiftshader_indirect", ""},
		{" SWIFTSHADER_INDIRECT ", ""},
		{"auto", ""},
		{"angle_indirect", ""},
		{"guest", ""},
		{"off", ""},
		{"vulkan", ""},
	} {
		got, err := NextGPU(c.mode)
		if c.want != "" {
			if err != nil || got != c.want {
				t.Errorf("NextGPU(%q) = %q, %v; want %q", c.mode, got, err, c.want)
			}
			continue
		}
		if err == nil || got != "" {
			t.Errorf("NextGPU(%q) = %q, %v; want a clear refusal", c.mode, got, err)
			continue
		}
		if !strings.Contains(err.Error(), "重新设置渲染方式") || (c.mode != "" && !strings.Contains(err.Error(), c.mode)) {
			t.Errorf("NextGPU(%q): %v", c.mode, err)
		}
	}
}

func TestNextHostComposerOffSharesQemuValue(t *testing.T) {
	o := ArgsOptions{GPUMode: "host", NextHostComposerOff: true, NextPlay: true, NextRamdisk: "ramdisk", NextBalloon: true}
	args, err := NextArgs("mas_3", 20030, 6144, o)
	q := slices.Index(args, "-qemu")
	if err != nil || q != len(args)-2 || q < 0 ||
		args[q+1] != "-device "+balloonDevice+",ioeventfd=off -set device.gpu0.x-gfxstream-composer=off" ||
		slices.Contains(args[:q], "-qemu") {
		t.Fatalf("expected one combined Next QEMU value: %v %q", err, args)
	}
}

func TestNextSystemGPUMemory(t *testing.T) {
	const off = "-VulkanAllocateDeviceMemoryOnly"
	for _, on := range []bool{false, true} {
		args, err := NextArgs("mas_3", 20030, 6144, ArgsOptions{GPUMode: "host", NextSystemGPUMemory: on})
		i := slices.Index(args, off)
		if err != nil || (i > 0) != on || on && args[i-1] != "-feature" {
			t.Fatalf("on=%v: %v %q", on, err, args)
		}
	}
}
