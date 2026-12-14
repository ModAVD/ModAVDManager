package report

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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

// writeRegistration writes the classic engine's runtime registration pid_<pid>.ini for the instance dir and its
// console port. The file is written now, after the process (Started in the past) started.
func writeRegistration(t *testing.T, localAppData string, pid uint32, instanceDir string, console int) {
	t.Helper()
	writeRegistrationIn(t, filepath.Join(localAppData, "Temp", "avd", "running"), pid, instanceDir, console)
}

// writeRegistrationIn writes pid_<pid>.ini in dir (a discovery directory of either engine).
func writeRegistrationIn(t *testing.T, dir string, pid uint32, instanceDir string, console int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprintf("[Global]\r\navd.dir = %s\r\nport.serial=%d\r\nport.adb=%d\r\n", instanceDir, console, console+1)
	if err := os.WriteFile(filepath.Join(dir, "pid_"+strconv.Itoa(int(pid))+".ini"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// pastStart is a process start time before the registrations the tests write.
func pastStart() time.Time { return time.Now().Add(-time.Minute) }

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
		{PID: 7001, Name: "qemu-system-x86_64.exe", CommandLine: "", Started: pastStart()},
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
	writeRegistration(t, la, 7002, filepath.Join(other, root.AvdDir, "mas_1.avd"), 20010)
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7002, Name: "qemu-system-x86_64.exe", CommandLine: "", Started: pastStart()},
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
		{PID: 7003, Name: "qemu-system-x86_64.exe", CommandLine: "", Started: pastStart()},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la})
	writeRegistration(t, la, 7003, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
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
		{PID: 7004, Name: "qemu-system-x86_64.exe", CommandLine: `qemu -avd mas_1 -ports 20010,20011`, Started: pastStart()},
		{PID: 7005, Name: "emulator.exe", CommandLine: ""},
		{PID: 7006, Name: "fishtank.exe", CommandLine: ""},
		{PID: 7007, Name: "qemu-system-x86_64.exe", CommandLine: "", Started: pastStart()},
	}
	c := liveOwnershipCollector(t, adb, procs, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la})
	writeRegistration(t, la, 7004, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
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

// A qemu its registration excludes and the auxiliary processes of the same instance in the scan snapshot: the
// direct queue checks the exclusion too, so nothing is collected; the auxiliary processes leave name and PID only.
func TestLiveExcludedQemuAndAuxiliaryTakeNothing(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la, other := testutil.TempDir(t), testutil.TempDir(t)
	shared := filepath.Join(other, "sdk", "emulator")
	writeRegistration(t, la, 7101, filepath.Join(other, root.AvdDir, "mas_1.avd"), 20010)
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7101, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
		{PID: 7102, Name: "emulator.exe", ExePath: filepath.Join(shared, "emulator.exe"),
			CommandLine: `emulator.exe -avd mas_1 -ports 20010,20011`},
		{PID: 7103, Name: "fishtank.exe", ExePath: filepath.Join(shared, "fishtank.exe"),
			CommandLine: `fishtank.exe @mas_1 -fishtank 20010`},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la})
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 0 {
		t.Fatalf("running = %+v", c.running)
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
	for _, want := range []string{"emulator.exe（pid 7102）", "fishtank.exe（pid 7103）", "登记指向别的实例目录"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary lacks %q:\n%s", want, out)
		}
	}
}

// The launcher and window program of a shared SDK name this root's instance and port, but no qemu registration of
// this root exists: they never make a permit, so nothing is collected; their name and PID are still summarized.
func TestLiveSharedSDKOnlyAuxiliaryNoPermit(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	shared := filepath.Join(testutil.TempDir(t), "sdk", "emulator")
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7201, Name: "emulator.exe", ExePath: filepath.Join(shared, "emulator.exe"),
			CommandLine: `emulator.exe -avd mas_1 -ports 20010,20011`},
		{PID: 7202, Name: "fishtank.exe", ExePath: filepath.Join(shared, "fishtank.exe"),
			CommandLine: `fishtank.exe @mas_1 -fishtank 20010`},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if c.cmdlineUnreadable || len(c.running) != 0 {
		t.Fatalf("cmdlineUnreadable %v, running %+v", c.cmdlineUnreadable, c.running)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	if n, _ := adb.seen(); n != 0 {
		t.Errorf("%d connections to the adb server", n)
	}
	out := strings.Join(c.lines, "\n")
	for _, want := range []string{"emulator.exe（pid 7201）", "fishtank.exe（pid 7202）", "辅助进程"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary lacks %q:\n%s", want, out)
		}
	}
}

// The registration's endpoint is the one collected: the device list entry of that exact console port is taken
// once, even though the qemu command line was unreadable.
func TestLiveRegisteredEndpointTakenOnce(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la := testutil.TempDir(t)
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7301, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: ""},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la})
	writeRegistration(t, la, 7301, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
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

// The registration names a console port the device list does not: the device is not collected.
func TestLiveRegisteredEndpointMismatchTakesNothing(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la := testutil.TempDir(t)
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7401, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: ""},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la})
	writeRegistration(t, la, 7401, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20015)
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	for _, r := range reqs {
		if strings.Contains(r, "emulator-20010") {
			t.Errorf("mismatched device was used: %q", r)
		}
	}
	out := strings.Join(c.lines, "\n")
	if !strings.Contains(out, "登记的端点 20015 和 emulator-20010 对不上，不采集") {
		t.Errorf("summary does not explain the mismatch:\n%s", out)
	}
	if len(c.liveSerials) != 0 {
		t.Errorf("liveSerials = %+v", c.liveSerials)
	}
}

// The new engine registers under this root's own LOCALAPPDATA; that registration is verified and permits live
// collection just like the classic one.
func TestLiveNextEngineRegistrationPermits(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7451, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: ""},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
	writeRegistrationIn(t, filepath.Join(c.root, "runtime", "next", "localappdata", "Temp", "avd", "running"),
		7451, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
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
}

// A later registration that excludes an instance drops the permit an earlier process gave it: the exclusion
// applies to the direct queue too, not only where the device list is read.
func TestLiveLaterExclusionDropsEarlierPermit(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la, other := testutil.TempDir(t), testutil.TempDir(t)
	writeRegistration(t, la, 7501, filepath.Join(testutil.TempDir(t), root.AvdDir, "mas_1.avd"), 20010)
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7501, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
		{PID: 7502, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: ""},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la})
	// the second process's registration names another root's mas_1
	writeRegistration(t, la, 7502, filepath.Join(other, root.AvdDir, "mas_1.avd"), 20010)
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 0 {
		t.Fatalf("running = %+v", c.running)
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
}
