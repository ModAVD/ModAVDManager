package hostlaunch

import (
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/guestctl"
)

func TestNextControlPort(t *testing.T) {
	o := ArgsOptions{NextPlay: true, NextRamdisk: "ksu.img", NextControl: "0123-4.sock", GPUMode: "host"}
	qemu := func(process engine.ProcessModel, o ArgsOptions) string {
		args, err := nextArgsFor(process, "mas_4", 20020, 4096, o)
		if err != nil {
			t.Fatal(err)
		}
		if at := slices.Index(args, "-qemu"); at >= 0 {
			return args[at+1]
		}
		return ""
	}
	want := "-chardev socket,id=modavdctl,server=on,wait=off,path=0123-4.sock -device virtserialport,chardev=modavdctl,name=" + guestctl.PortName
	if got := qemu(engine.WindowsNextProcess, o); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	off, stock := o, o
	off.NextControl, stock.NextRamdisk = "", ""
	for name, got := range map[string]string{
		"off": qemu(engine.WindowsNextProcess, off), "stock ramdisk": qemu(engine.WindowsNextProcess, stock),
		"Linux": qemu(engine.LinuxNextProcess, o),
	} {
		if strings.Contains(got, "modavdctl") {
			t.Errorf("%s has the port: %s", name, got)
		}
	}
}
