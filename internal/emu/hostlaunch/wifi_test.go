package hostlaunch

import (
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
)

// TestNextWiFiArgs: the second NIC and the switch that keeps the image from creating its own wlan0 come together, and
// only on a Windows boot that carries the guest module. One without the other would leave the guest without wlan0, or
// with two makers of it.
func TestNextWiFiArgs(t *testing.T) {
	full := ArgsOptions{GPUMode: "host", NextPlay: true, NextRamdisk: "ksu.img", NextWiFi: true}
	with := func(change func(*ArgsOptions)) ArgsOptions {
		o := full
		change(&o)
		return o
	}
	const nic = "-netdev user,id=modavdwifi,ipv6=off,dhcpstart=10.0.2.16 -device virtio-net-pci,netdev=modavdwifi,addr=0x1d"
	for _, tc := range []struct {
		name    string
		process engine.ProcessModel
		o       ArgsOptions
		want    bool
	}{
		{"on", engine.WindowsNextProcess, full, true},
		{"off", engine.WindowsNextProcess, with(func(o *ArgsOptions) { o.NextWiFi = false }), false},
		{"no module", engine.WindowsNextProcess, with(func(o *ArgsOptions) { o.NextRamdisk = "" }), false},
		{"not Play", engine.WindowsNextProcess, with(func(o *ArgsOptions) { o.NextPlay = false }), false},
		{"Linux", engine.LinuxNextProcess, full, false},
		{"Mac", engine.DarwinNextProcess, with(func(o *ArgsOptions) { o.NextRamdisk = "" }), false},
		{"with the balloon and the composer", engine.WindowsNextProcess,
			with(func(o *ArgsOptions) { o.NextBalloon, o.NextHostComposerOff = true, true }), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, err := nextArgsFor(tc.process, "mas_7", 20070, 4096, tc.o)
			if err != nil {
				t.Fatal(err)
			}
			feature := slices.Index(args, "-VirtioWifi")
			if (feature > 0 && args[feature-1] == "-feature") != tc.want {
				t.Errorf("-feature -VirtioWifi: want %t: %q", tc.want, args)
			}
			var qemu string
			if k := slices.Index(args, "-qemu"); k >= 0 {
				// The launcher takes one value after -qemu, and options after it would go to QEMU.
				if k != len(args)-2 || feature > k {
					t.Fatalf("-qemu is not last with one value: %q", args)
				}
				qemu = args[k+1]
			}
			if strings.HasSuffix(qemu, nic) != tc.want || strings.Contains(qemu, "modavdwifi") != tc.want {
				t.Errorf("NIC: want %t: %q", tc.want, qemu)
			}
		})
	}
}
