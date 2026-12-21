package boot

import (
	"modavd/internal/host"
	"modavd/internal/root"
	"strconv"
	"testing"
)

// TestOtherRootQemu: only a qemu that is instance i by name and ports and that the root check gives to another root.
func TestOtherRootQemu(t *testing.T) {
	c := root.PortPlan{Base: root.DefaultPortBase}.Console(3)
	ports := strconv.Itoa(c) + "," + strconv.Itoa(c+1)
	qemu := host.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe", Created: 1}
	exe := `D:\ModAVD\sdk\emulator\qemu\windows-x86_64\qemu-system-x86_64-headless.exe`
	args := []string{exe, "-avd", "mas_3", "-ports", ports, "-grpc", strconv.Itoa(c + 2)}
	notOurs := func(host.Process) bool { return false }
	ours := func(host.Process) bool { return true }
	cases := []struct {
		name    string
		q       host.Process
		cmdline []string
		ours    func(host.Process) bool
		want    bool
	}{
		{"another root's mas_3", qemu, args, notOurs, true},
		{"our own mas_3", qemu, args, ours, false},
		{"windowed qemu", host.Process{PID: 1, Name: "qemu-system-x86_64.exe"}, args, notOurs, true},
		{"not a qemu", host.Process{PID: 1, Name: "adb.exe"}, args, notOurs, false},
		{"another name", qemu, []string{exe, "-avd", "mas_4", "-ports", ports}, notOurs, false},
		{"other ports", qemu, []string{exe, "-avd", "mas_3", "-ports", "5554,5555"}, notOurs, false},
		{"no arguments", qemu, nil, notOurs, false},
	}
	for _, k := range cases {
		if got := otherRootQemu(k.q, k.cmdline, 3, c, k.ours); got != k.want {
			t.Errorf("%s: otherRootQemu = %v, want %v", k.name, got, k.want)
		}
	}
	// a root with a plan of its own: the default root's mas_3 is not on its ports
	if otherRootQemu(qemu, args, 3, root.PortPlan{Base: 21000}.Console(3), notOurs) {
		t.Error("plan 21000: the default root's mas_3 counted as on our ports")
	}
}
