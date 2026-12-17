package report

import (
	"os"
	"strings"
	"testing"

	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestProcessOwnerText(t *testing.T) {
	for _, c := range []struct {
		o    ProcessOwner
		want string
	}{
		{ProcessOwner{}, "打不开进程（多半是别的账户、系统账户或管理员身份运行的）"},
		{ProcessOwner{Opened: true, Who: OwnerSelf, ElevationKnown: true}, "和本程序同一个账户，未提权"},
		{ProcessOwner{Opened: true, Who: OwnerSelf, ElevationKnown: true, Elevated: true}, "和本程序同一个账户，已提权（管理员身份）"},
		{ProcessOwner{Opened: true, Who: OwnerSystem, ElevationKnown: true, Elevated: true}, "SYSTEM 或系统服务账户，已提权（管理员身份）"},
		{ProcessOwner{Opened: true, Who: OwnerOther, ElevationKnown: true}, "另一个账户，未提权"},
		{ProcessOwner{Opened: true}, "账户读不到，提权状态读不到"},
	} {
		if got := c.o.text(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.o, got, c.want)
		}
	}
}

// ownerTestHost is a host that tells who runs a process, with two adb servers and a program writing the report.
type ownerTestHost struct {
	portProcessHost
	listeners []Listener
	owners    map[uint32]ProcessOwner
}

func (h ownerTestHost) Listeners() ([]Listener, error) { return h.listeners, nil }
func (h ownerTestHost) ProcessOwner(pid uint32) ProcessOwner {
	return h.owners[pid]
}

// Each adb server listener, and each adb.exe in the process section, says whose it is: the one that cannot be opened
// is named as such, and the program's own elevation comes first. A host that cannot tell leaves the lines as they were.
func TestCollectAdbServerOwners(t *testing.T) {
	procs := []Process{{PID: 11, Name: "adb.exe", ExePath: `C:\tools\adb.exe`}, {PID: 12, Name: "adb.exe"}}
	h := ownerTestHost{
		portProcessHost: portProcessHost{Host: &fakeHost{sc: &scenario{}}, processes: procs},
		listeners:       []Listener{{Addr: "127.0.0.1", Port: 20391, PID: 11}, {Addr: "127.0.0.1", Port: 20392, PID: 12}},
		owners: map[uint32]ProcessOwner{
			11: {Opened: true, Who: OwnerSelf, ElevationKnown: true},
			// 12 cannot be opened
		},
	}
	h.owners[uint32(os.Getpid())] = ProcessOwner{Opened: true, Who: OwnerSelf, ElevationKnown: true}
	local := testutil.TempDir(t)
	c := &collector{root: testutil.TempDir(t), h: h, plan: root.PortPlan{Base: root.DefaultPortBase},
		opt: CollectOptions{getenv: func(string) string { return local }}}
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(c.lines, "\n")
	want := "本程序（生成这份问题包的程序）：未提权\n" +
		"端口 20391（127.0.0.1）  pid 11  C:\\tools\\adb.exe\n  运行身份：和本程序同一个账户，未提权\n" +
		"端口 20392（127.0.0.1）  pid 12  （路径读不到）\n  运行身份：打不开进程（多半是别的账户、系统账户或管理员身份运行的）"
	if !strings.Contains(out, want) {
		t.Errorf("listener section:\n%s", out)
	}

	c = &collector{root: testutil.TempDir(t), h: h, stage: testutil.TempDir(t),
		opt: CollectOptions{getenv: func(string) string { return local }}}
	if err := c.adbProcesses(); err != nil {
		t.Fatal(err)
	}
	out = strings.Join(c.lines, "\n")
	for _, want := range []string{"本程序（生成这份问题包的程序）：未提权", "  pid 11  启动于 ", "    运行身份：和本程序同一个账户，未提权",
		"    运行身份：打不开进程（多半是别的账户、系统账户或管理员身份运行的）"} {
		if !strings.Contains(out, want) {
			t.Errorf("process section lacks %q:\n%s", want, out)
		}
	}

	// a host without the owner reading: no owner lines at all
	plain := portProcessHost{Host: &fakeHost{sc: &scenario{}}, processes: procs}
	c = &collector{root: testutil.TempDir(t), h: plain, stage: testutil.TempDir(t),
		opt: CollectOptions{getenv: func(string) string { return local }}}
	if err := c.adbProcesses(); err != nil {
		t.Fatal(err)
	}
	if out := strings.Join(c.lines, "\n"); strings.Contains(out, "运行身份") || strings.Contains(out, "本程序（生成") {
		t.Errorf("owner lines without a reading host:\n%s", out)
	}
}
