//go:build windows

package hostlaunch

import (
	"reflect"
	"testing"
)

// The classic engine's argument lists, recorded at the commit this test was added. They
// pin the bytes the per-engine split must not change; a real change to a classic boot
// argument has to update them on purpose.
var (
	classicGoldenHeadless = []string{"-avd", "mas_3", "-no-snapshot", "-gpu", "host", "-ports", "20030,20031", "-grpc", "20032",
		"-grpc-use-token", "-audio", "none", "-memory", "4096", "-no-window", "-no-boot-anim",
		"-feature", "-QuickbootFileBacked", "-feature", "-VirtioSndCard", "-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream", "-feature", "-BluetoothEmulation", "-feature", "-Uwb",
		"-qemu", "-global", "virtio-blk-device.write-cache=off", "-global", "virtio-blk-device.config-wce=off",
		"-device", "virtio-balloon-pci,free-page-reporting=on", "-append", "tsc=nowatchdog"}
	classicGoldenWindow = []string{"-avd", "mas_3", "-no-snapshot", "-gpu", "host", "-ports", "20030,20031", "-grpc", "20032",
		"-grpc-use-token", "-memory", "6144", "-save-path", `X:\Pictures\ModAVD`, "-no-boot-anim",
		"-feature", "-QuickbootFileBacked", "-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream", "-feature", "-BluetoothEmulation", "-feature", "-Uwb",
		"-qemu", "-global", "virtio-blk-device.write-cache=off", "-global", "virtio-blk-device.config-wce=off",
		"-device", "virtio-balloon-pci,free-page-reporting=on", "-append", "tsc=nowatchdog"}
	classicGoldenExtra = []string{"-avd", "mas_0", "-no-snapshot", "-gpu", "host", "-ports", "20000,20001", "-grpc", "20002",
		"-grpc-use-token", "-audio", "none", "-memory", "3072", "-no-window", "-no-boot-anim",
		"-feature", "-QuickbootFileBacked", "-feature", "-VirtioSndCard", "-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream", "-feature", "-BluetoothEmulation", "-feature", "-Uwb",
		"-qemu", "-global", "virtio-blk-device.write-cache=off", "-global", "virtio-blk-device.config-wce=off",
		"-device", "virtio-balloon-pci,free-page-reporting=on", "-append", "tsc=nowatchdog",
		"-global", "virtio-blk-pci.ioeventfd=off", "-acpitable", `file=..\..\avd\mas_0.avd\modavd-cst.aml`}
)

// TestClassicLaunchArgsGolden: ClassicArgs keeps the classic engine's exact output.
func TestClassicLaunchArgsGolden(t *testing.T) {
	for _, c := range []struct {
		name    string
		avdName string
		console int
		memory  int
		o       ArgsOptions
		extra   []string
		want    []string
	}{
		{"Headless", "mas_3", 20030, 4096, ArgsOptions{Headless: true}, nil, classicGoldenHeadless},
		{"window, Sound, save path", "mas_3", 20030, 6144,
			ArgsOptions{Sound: true, SavePath: `X:\Pictures\ModAVD`}, nil, classicGoldenWindow},
		{"extra qemu args", "mas_0", 20000, 3072, ArgsOptions{Headless: true},
			[]string{"-global", "virtio-blk-pci.ioeventfd=off", "-acpitable", `file=..\..\avd\mas_0.avd\modavd-cst.aml`},
			classicGoldenExtra},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ClassicArgs(c.avdName, c.console, c.memory, c.o, c.extra...); !reflect.DeepEqual(got, c.want) {
				t.Errorf("changed:\n got %q\nwant %q", got, c.want)
			}
		})
	}
}
