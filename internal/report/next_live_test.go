package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// nextQemuCommand is the new engine's qemu as the process table shows it: no -avd (that
// option is the classic engine's), the instance only somewhere in a path.
func nextQemuCommand(rootDir string) string {
	return `qemu-system-x86_64.exe -kernel kernel-ranchu ` +
		`-drive file=` + filepath.Join(rootDir, root.AvdDir, "mas_7.avd", "userdata.img")
}

// needNextEngine skips a test where there is no new engine (it exists on Windows x64 only for now): its
// registration directory is not looked at on such a platform, so nothing here can be found.
func needNextEngine(t *testing.T) {
	t.Helper()
	if _, ok := engine.For(engine.Next); !ok {
		t.Skip("no new engine on this platform")
	}
}

// nextRegistrationDir is where the new engine of a root writes pid_<pid>.ini.
func nextRegistrationDir(c *collector) string {
	return filepath.Join(c.root, "runtime", "next", "localappdata", "Temp", "avd", "running")
}

// The new engine's qemu is named only by its runtime registration (its command line has
// no -avd), so it must be found, listed and collected - also when only that instance is
// selected (-i), where an unnamed process used to be dropped without a line.
func TestNextEngineQemuFoundByRegistration(t *testing.T) {
	needNextEngine(t)
	adb := startFakeAdb(t, liveAdbData("emulator-20070\tdevice\n", "emulator-20070"))
	guardDials(t, adb.port())
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 8101, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: nextQemuCommand("E:\\r")},
	}, []string{"mas_7"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
	c.engines[7] = engine.Next
	c.opt.Instances = []int{7}
	writeRegistrationIn(t, nextRegistrationDir(c), 8101, filepath.Join(c.root, root.AvdDir, "mas_7.avd"), 20070)

	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 1 || c.running[0].name != "mas_7" || c.running[0].consolePort != 20070 {
		t.Fatalf("running = %+v", c.running)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	if n := countRequests(reqs, "emulator-20070 exec:screencap -p"); n != 1 {
		t.Errorf("screencap requests = %d, want 1 (%q)", n, reqs)
	}
	if n := countRequests(reqs, "emulator-20070 shell,v2,raw:getprop"); n != 1 {
		t.Errorf("getprop requests = %d, want 1 (%q)", n, reqs)
	}
}

// With the command line unreadable, a matching registration is enough for the new
// engine: it is collected directly, without the classic device-list fallback.
func TestNextEngineUnreadableQemuClaimedByRegistration(t *testing.T) {
	needNextEngine(t)
	adb := startFakeAdb(t, liveAdbData("emulator-20070\tdevice\n", "emulator-20070"))
	guardDials(t, adb.port())
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 8102, Name: "qemu-system-x86_64.exe", Started: pastStart()},
	}, []string{"mas_7"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
	c.engines[7] = engine.Next
	c.opt.Instances = []int{7}
	writeRegistrationIn(t, nextRegistrationDir(c), 8102, filepath.Join(c.root, root.AvdDir, "mas_7.avd"), 20070)

	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if c.cmdlineUnreadable {
		t.Error("the registration-claimed qemu opened the device-list fallback")
	}
	if len(c.running) != 1 || c.running[0].name != "mas_7" {
		t.Fatalf("running = %+v", c.running)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	if n := countRequests(reqs, "emulator-20070 exec:screencap -p"); n != 1 {
		t.Errorf("screencap requests = %d, want 1 (%q)", n, reqs)
	}
}

// Without a registration the new engine's qemu cannot be tied to an instance: it is
// not collected, and the summary says so.
func TestNextEngineQemuWithoutRegistrationNotCollected(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20070\tdevice\n", "emulator-20070"))
	guardDials(t, adb.port())
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 8103, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: nextQemuCommand("E:\\r")},
	}, []string{"mas_7"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
	c.engines[7] = engine.Next

	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 0 {
		t.Fatalf("running = %+v", c.running)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "不是本目录的实例，跳过") {
		t.Errorf("summary does not explain the unnamed process:\n%s", out)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	if n, reqs := adb.seen(); n != 0 {
		t.Errorf("%d connections to the adb server (%q), want none", n, reqs)
	}
}

// A registration naming another root's instance directory excludes the process: the
// new engine may only be claimed by a registration that points at this root.
func TestNextEngineQemuRegistrationOfAnotherInstanceExcluded(t *testing.T) {
	needNextEngine(t)
	adb := startFakeAdb(t, liveAdbData("emulator-20070\tdevice\n", "emulator-20070"))
	guardDials(t, adb.port())
	other := testutil.TempDir(t)
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 8104, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: nextQemuCommand("E:\\r")},
	}, []string{"mas_7"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
	c.engines[7] = engine.Next
	writeRegistrationIn(t, nextRegistrationDir(c), 8104, filepath.Join(other, root.AvdDir, "mas_7.avd"), 20070)

	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 0 {
		t.Fatalf("running = %+v", c.running)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "登记指向别的实例目录，跳过") {
		t.Errorf("summary does not say the registration is another root's:\n%s", out)
	}
}

// An instance without a usable su skips the commands that want root (with one line, not
// an error) and collects everything that does not need it.
func TestNextEngineNoRootSkipsRootCommands(t *testing.T) {
	needNextEngine(t)
	data := liveAdbData("emulator-20070\tdevice\n", "emulator-20070")
	s := data.Serials["emulator-20070"]
	s.Shell["su 0 dmesg || dmesg"] = scenarioShell{Err: "dmesg: klogctl: Operation not permitted\n", Exit: intp(1)}
	s.Shell["su 0 id -u"] = scenarioShell{Err: "su: permission denied\n", Exit: intp(1)}
	s.Shell["date '+%Y-%m-%d %H:%M:%S'"] = scenarioShell{Out: "2026-01-10 09:00:00\n"}
	data.Serials["emulator-20070"] = s
	adb := startFakeAdb(t, data)
	guardDials(t, adb.port())
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 8105, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: nextQemuCommand("E:\\r")},
	}, []string{"mas_7"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
	c.engines[7] = engine.Next
	writeRegistrationIn(t, nextRegistrationDir(c), 8105, filepath.Join(c.root, root.AvdDir, "mas_7.avd"), 20070)

	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(c.lines, "\n")
	if !strings.Contains(out, "这台实例没有 root，跳过 dmesg") || !strings.Contains(out, "内核输出在模拟器日志里") {
		t.Errorf("summary does not explain the skipped root command:\n%s", out)
	}
	if strings.Contains(out, "dmesg 出错") {
		t.Errorf("the skipped root command was reported as an error:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(c.stage, "live", "mas_7-dmesg.txt")); !os.IsNotExist(err) {
		t.Errorf("dmesg was written without root: %v", err)
	}
	for _, name := range []string{"screen-mas_7.png", "mas_7-getprop.txt", "mas_7-window-focus.txt",
		"mas_7-logcat-crash.txt", "mas_7-dropbox.txt"} {
		if _, err := os.Stat(filepath.Join(c.stage, "live", name)); err != nil {
			t.Errorf("%s not collected: %v", name, err)
		}
	}
}
