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

func TestNextWorkArg(t *testing.T) {
	work := guestctl.WorkPlan{DownloadDisk: "on"}.Arg()
	full := ArgsOptions{NextPlay: true, NextRamdisk: "ksu.img", NextControl: "4.sock", NextWork: work, GPUMode: "host"}
	noPort, stock := full, full
	noPort.NextControl, stock.NextRamdisk = "", ""
	for _, c := range []struct {
		name    string
		process engine.ProcessModel
		o       ArgsOptions
		want    bool
	}{
		{"Windows", engine.WindowsNextProcess, full, true},
		{"no port to read the result from", engine.WindowsNextProcess, noPort, false},
		{"stock ramdisk", engine.WindowsNextProcess, stock, false},
		{"Linux", engine.LinuxNextProcess, full, false},
	} {
		args, err := nextArgsFor(c.process, "mas_4", 20020, 4096, c.o)
		if err != nil {
			t.Fatal(err)
		}
		at := slices.Index(args, "-append")
		if got := at >= 0 && slices.Contains(strings.Fields(args[at+1]), work); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDigitalisTryArg(t *testing.T) {
	try := guestctl.DigitalisTry()
	full := ArgsOptions{NextPlay: true, NextRamdisk: "ksu.img", NextDigitalis: strings.Repeat("a", 64), NextDigitalisTry: try, GPUMode: "host"}
	google, stock := full, full
	google.NextDigitalis, stock.NextRamdisk = "", ""
	for _, c := range []struct {
		name    string
		process engine.ProcessModel
		o       ArgsOptions
		want    bool
	}{
		{"Windows", engine.WindowsNextProcess, full, true},
		{"Google", engine.WindowsNextProcess, google, false},
		{"stock ramdisk", engine.WindowsNextProcess, stock, false},
		{"Linux", engine.LinuxNextProcess, full, false},
	} {
		args, err := nextArgsFor(c.process, "mas_4", 20020, 4096, c.o)
		if err != nil {
			t.Fatal(err)
		}
		at := slices.Index(args, "-append")
		if got := at >= 0 && slices.Contains(strings.Fields(args[at+1]), try); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
