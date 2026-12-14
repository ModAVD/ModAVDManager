package report

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"modavd/internal/diagnostics"
	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// The live entries (screenshot, the live commands and the adb-device fallback) all take the process scan's
// ownership result: a device is collected only when it is confirmed to be this root's.

// livePng is a few bytes with the PNG signature: screenshot accepts it.
var livePng = append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, 8)...)

// liveAdbData answers the host protocol for the devices named in serials.
func liveAdbData(devices string, serials ...string) scenarioAdb {
	data := scenarioAdb{Devices: devices, Serials: map[string]scenarioSerial{}}
	for _, s := range serials {
		data.Serials[s] = scenarioSerial{
			Features: "shell_v2",
			Shell:    map[string]scenarioShell{"getprop": {Out: "x\n"}},
			Exec:     map[string]struct{ B64 string }{"screencap -p": {B64: base64.StdEncoding.EncodeToString(livePng)}},
		}
	}
	return data
}

// liveOwnershipHost is a fake computer whose processes and listeners the test gives.
type liveOwnershipHost struct {
	portProcessHost
	listeners []Listener
}

func (h liveOwnershipHost) Listeners() ([]Listener, error) { return h.listeners, nil }

// liveOwnershipCollector is a collector with the fake process table and an empty diagnostics state, ready for
// runningAndAdb and live. env is its environment (LOCALAPPDATA for the runtime registrations).
func liveOwnershipCollector(t *testing.T, adb *fakeAdb, procs []Process, instances []string, env map[string]string) *collector {
	t.Helper()
	const adbPID = 42
	procs = append([]Process{{PID: adbPID, Name: "adb.exe"}}, procs...)
	h := liveOwnershipHost{
		portProcessHost: portProcessHost{Host: &fakeHost{sc: &scenario{}}, processes: procs},
		listeners:       []Listener{{Addr: "127.0.0.1", Port: adb.port(), PID: adbPID}},
	}
	return &collector{
		ctx: context.Background(), root: testutil.TempDir(t), h: h, stage: testutil.TempDir(t),
		adbPort: adb.port(), plan: root.PortPlan{Base: root.DefaultPortBase},
		instances: instances, engines: map[int]engine.Kind{}, diagnostics: map[int]diagnostics.State{},
		opt: CollectOptions{getenv: func(k string) string { return env[k] }},
	}
}

// writeRegistration writes the classic engine's runtime registration pid_<pid>.ini for the instance dir.
func writeRegistration(t *testing.T, localAppData string, pid uint32, instanceDir string) {
	t.Helper()
	dir := filepath.Join(localAppData, "Temp", "avd", "running")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	text := "[Global]\r\navd.dir = " + instanceDir + "\r\n"
	if err := os.WriteFile(filepath.Join(dir, "pid_"+strconv.Itoa(int(pid))+".ini"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func countRequests(reqs []string, want string) int {
	n := 0
	for _, r := range reqs {
		if r == want {
			n++
		}
	}
	return n
}

// An emulator whose command line cannot be read and whose registration names no instance directory is not
// evidence for this root: the device list only leaves its name and port, no screenshot and no live command.
func TestLiveFallbackUnconfirmedTakesNothing(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7001, Name: "qemu-system-x86_64.exe", CommandLine: ""},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if !c.cmdlineUnreadable || len(c.running) != 0 {
		t.Fatalf("cmdlineUnreadable %v, running %+v", c.cmdlineUnreadable, c.running)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	for _, r := range reqs {
		if strings.Contains(r, "emulator-20010") {
			t.Errorf("unconfirmed device was used: %q", r)
		}
	}
	if len(c.liveSerials) != 0 {
		t.Errorf("liveSerials = %+v", c.liveSerials)
	}
	out := strings.Join(c.lines, "\n")
	if !strings.Contains(out, "emulator-20010（device）→ mas_1") || !strings.Contains(out, "归属没确认，不采集现场") {
		t.Errorf("summary does not leave name and port only:\n%s", out)
	}
	if strings.Contains(out, "mas_1（emulator-20010，实例名是推算的）") {
		t.Errorf("unconfirmed instance was taken:\n%s", out)
	}
}

// A registration naming another root's instance directory excludes it: no fallback may put it back.
func TestLiveFallbackExcludedIsNeverTaken(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la, other := testutil.TempDir(t), testutil.TempDir(t)
	writeRegistration(t, la, 7002, filepath.Join(other, root.AvdDir, "mas_1.avd"))
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7002, Name: "qemu-system-x86_64.exe", CommandLine: ""},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la})
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	for _, r := range reqs {
		if strings.Contains(r, "emulator-20010") {
			t.Errorf("excluded device was used: %q", r)
		}
	}
	out := strings.Join(c.lines, "\n")
	if !strings.Contains(out, "登记指向别的实例目录，不采集") {
		t.Errorf("summary does not say it was excluded:\n%s", out)
	}
	if strings.Contains(out, "mas_1（emulator-20010，实例名是推算的）") {
		t.Errorf("excluded instance was taken:\n%s", out)
	}
}

// The scenario the fallback was kept for: the emulator runs elevated, its command line is unreadable, but its
// runtime registration names this root's instance directory. It is still collected, once.
func TestLiveFallbackRegisteredOwnInstanceIsTakenOnce(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la := testutil.TempDir(t)
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7003, Name: "qemu-system-x86_64.exe", CommandLine: ""},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la})
	writeRegistration(t, la, 7003, filepath.Join(c.root, root.AvdDir, "mas_1.avd"))
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	if n := countRequests(reqs, "emulator-20010 exec:screencap -p"); n != 1 {
		t.Errorf("screencap requests = %d, want 1 (%q)", n, reqs)
	}
	if n := countRequests(reqs, "emulator-20010 shell,v2,raw:getprop"); n != 1 {
		t.Errorf("getprop requests = %d, want 1 (%q)", n, reqs)
	}
	if len(c.liveSerials) != 1 {
		t.Errorf("liveSerials = %+v", c.liveSerials)
	}
}

// A readable qemu is collected from its command line; the unreadable launcher and window program of the same
// instance must not add it a second time through the fallback.
func TestLiveOwnQemuOnceDespiteUnreadableLauncher(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la := testutil.TempDir(t)
	procs := []Process{
		{PID: 7004, Name: "qemu-system-x86_64.exe", CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
		{PID: 7005, Name: "emulator.exe", CommandLine: ""},
		{PID: 7006, Name: "fishtank.exe", CommandLine: ""},
		{PID: 7007, Name: "qemu-system-x86_64.exe", CommandLine: ""},
	}
	c := liveOwnershipCollector(t, adb, procs, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la})
	writeRegistration(t, la, 7004, filepath.Join(c.root, root.AvdDir, "mas_1.avd"))
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 1 || c.running[0].name != "mas_1" {
		t.Fatalf("running = %+v", c.running)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	if n := countRequests(reqs, "emulator-20010 exec:screencap -p"); n != 1 {
		t.Errorf("screencap requests = %d, want 1 (%q)", n, reqs)
	}
	if n := countRequests(reqs, "emulator-20010 shell,v2,raw:getprop"); n != 1 {
		t.Errorf("getprop requests = %d, want 1 (%q)", n, reqs)
	}
}

// Only a qemu whose command line is unreadable opens the device-list fallback: the launcher and window program
// are auxiliary, and an unreadable one of theirs is no reason to ask the device list.
func TestUnreadableLauncherDoesNotOpenFallback(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n"))
	guardDials(t, adb.port())
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7008, Name: "emulator.exe", CommandLine: ""},
		{PID: 7009, Name: "fishtank.exe", CommandLine: ""},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if c.cmdlineUnreadable {
		t.Fatal("an unreadable launcher opened the device-list fallback")
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	if n, _ := adb.seen(); n != 0 {
		t.Errorf("%d connections to the adb server", n)
	}
}
