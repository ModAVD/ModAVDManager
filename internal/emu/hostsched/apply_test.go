package hostsched

import (
	"testing"

	"modavd/internal/host"
	"modavd/internal/root"
)

// qemuCores without an instance of this root: "-cores N" on the command line, else the default.
func TestQemuCoresCommandLine(t *testing.T) {
	for _, c := range []struct {
		cmdline []string
		want    int
	}{
		{[]string{"qemu.exe", "-avd", "mas_3", "-cores", "4"}, 4},
		{[]string{"qemu.exe", "-avd", "mas_3"}, 6},
		{[]string{"qemu.exe", "-cores", "x"}, 6},
		{[]string{"qemu.exe", "-cores", "0"}, 6},
		{[]string{"qemu.exe", "-cores"}, 6},
		{[]string{"qemu-system-x86_64.exe", "-name", "mas_3,debug-threads=on", "-smp", "8", "-cpu", "SandyBridge"}, 8},
	} {
		if got := qemuCores(nil, host.Process{}, c.cmdline, nil, root.PortPlan{}, 6, nil); got != c.want {
			t.Errorf("%v: %d, want %d", c.cmdline, got, c.want)
		}
	}
}
