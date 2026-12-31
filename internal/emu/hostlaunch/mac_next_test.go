package hostlaunch

import (
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
)

func TestMacNextArgs(t *testing.T) {
	for _, sound := range []bool{false, true} {
		o := ArgsOptions{GPUMode: "host", NextPlay: true, Headless: true, Sound: sound}
		got, err := nextArgsFor(engine.DarwinNextProcess, "mas_3", 21230, 4096, o)
		want := []string{"-avd", "mas_3", "-no-snapshot", "-no-window", "-memory", "4096", "-ports", "21230,21231", "-grpc", "21232", "-grpc-use-token", "-accel", "on", "-gpu", "host", "-no-netsim", "-no-metrics"}
		if !sound {
			want = append(want, "-no-audio")
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("sound %v: %q, %v", sound, got, err)
		}
		for _, flag := range []string{"-no-qt", "-share-vid", "-qemu", "-ramdisk", "-show-kernel", "-grpc-use-jwt", "VulkanBatchedDescriptorSetUpdate"} {
			if slices.Contains(got, flag) {
				t.Errorf("unexpected switch %s", flag)
			}
		}
	}
	for name, mutate := range map[string]func(*ArgsOptions){
		"renderer": func(o *ArgsOptions) { o.GPUMode = "software" },
		"ramdisk":  func(o *ArgsOptions) { o.NextRamdisk = "other.img" },
		"modules":  func(o *ArgsOptions) { o.NextServiceID = "unexpected" },
		"balloon":  func(o *ArgsOptions) { o.NextBalloon = true },
		"composer": func(o *ArgsOptions) { o.NextHostComposerOff = true },
		"linker":   func(o *ArgsOptions) { o.NextLinkerAlias = true },
	} {
		t.Run(name, func(t *testing.T) {
			o := ArgsOptions{GPUMode: "host", NextPlay: true, Headless: true}
			mutate(&o)
			args, err := nextArgsFor(engine.DarwinNextProcess, "mas_0", 21200, 4096, o)
			if errs.CodeOf(err) != errs.Unsupported || len(args) != 0 {
				t.Fatalf("accepted Mac extension %q %v", args, err)
			}
		})
	}
}

func TestNextProcessArgumentsStaySeparate(t *testing.T) {
	for _, p := range []engine.ProcessModel{engine.LinuxNextProcess, engine.WindowsNextProcess} {
		args, err := nextArgsFor(p, "mas_0", 21200, 4096, ArgsOptions{GPUMode: "host", Headless: true, NextPlay: true, NextBalloon: true, NextRamdisk: "boot.img", NextLinkerAlias: true})
		if err != nil || !slices.Contains(args, "-share-vid") || !slices.Contains(args, "-ramdisk") ||
			strings.Contains(strings.Join(args, " "), "modavd.linker_alias=1") != (p == engine.LinuxNextProcess) ||
			slices.Contains(args, "-no-qt") != (p == engine.LinuxNextProcess) || slices.Contains(args, "-qemu") != (p == engine.WindowsNextProcess) {
			t.Fatalf("process %v: %q, %v", p, args, err)
		}
	}
}

func TestMacNextVerifiedSharedVideo(t *testing.T) {
	got, err := nextArgsFor(engine.DarwinNextProcess, "mas_1", 21210, 4096, ArgsOptions{GPUMode: "host", NextPlay: true, Headless: true, DarwinSharedVideo: true})
	if err != nil || !slices.Contains(got, "-share-vid") || !slices.Contains(got, "-grpc-use-token") ||
		!strings.Contains(strings.Join(got, " "), "-feature VulkanBatchedDescriptorSetUpdate") {
		t.Fatalf("%v %v", got, err)
	}
}
