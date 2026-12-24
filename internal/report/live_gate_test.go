package report

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/diagnostics"
	"modavd/internal/engine"
	"modavd/internal/framerate"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// The identity recheck is one gate before every live read: the screenshot, every live command and the delayed
// frame rate sample. Once it fails, that instance is read no more. These tests use empty diagnostic doubles.

// flipProcessHost serves a process table the test can replace between live reads: after flipAfter(n) more qemu
// scans the old table is replaced, and onFlip runs once at that moment.
type flipProcessHost struct {
	liveOwnershipHost
	adb    Process
	after  []Process
	onFlip func()

	mu        sync.Mutex
	procs     []Process
	remaining int
}

func newFlipProcessHost(adbPID uint32, adbPort int, procs []Process) *flipProcessHost {
	return &flipProcessHost{
		liveOwnershipHost: liveOwnershipHost{
			portProcessHost: portProcessHost{Host: &fakeHost{sc: &scenario{}}},
			listeners:       []Listener{{Addr: "127.0.0.1", Port: adbPort, PID: adbPID}},
		},
		adb:   Process{PID: adbPID, Name: "adb.exe"},
		procs: procs,
	}
}

// flipAfter keeps the current table for n more qemu process scans, then serves after.
func (h *flipProcessHost) flipAfter(n int) {
	h.mu.Lock()
	h.remaining = n
	h.mu.Unlock()
}

// flipNow replaces the table at once.
func (h *flipProcessHost) flipNow() {
	h.mu.Lock()
	h.procs = h.after
	h.remaining = 0
	h.mu.Unlock()
}

func (h *flipProcessHost) Processes(match func(string) bool) ([]Process, error) {
	h.mu.Lock()
	procs := h.procs
	flipped := false
	if h.remaining > 0 && match("qemu-system-x86_64.exe") {
		h.remaining--
		if h.remaining == 0 {
			h.procs = h.after
			flipped = true
		}
	}
	all := append([]Process{h.adb}, procs...)
	h.mu.Unlock()
	if flipped && h.onFlip != nil {
		h.onFlip()
	}
	var out []Process
	for _, p := range all {
		if match(p.Name) {
			out = append(out, p)
		}
	}
	return out, nil
}

// liveOwnershipCollectorWithHost is liveOwnershipCollector with a given host.
func liveOwnershipCollectorWithHost(t *testing.T, adb *fakeAdb, h Host, instances []string, env map[string]string, rootDir string) *collector {
	t.Helper()
	return &collector{
		ctx: context.Background(), root: rootDir, h: h, stage: testutil.TempDir(t),
		adbPort: adb.port(), plan: root.PortPlan{Base: root.DefaultPortBase},
		instances: instances, engines: map[int]engine.Kind{}, diagnostics: map[int]diagnostics.State{},
		opt: CollectOptions{getenv: func(k string) string { return env[k] }},
	}
}

// deviceReads counts the requests that reached a device (the service after host:transport:<serial>).
func deviceReads(reqs []string, serial string) []string {
	var out []string
	for _, r := range reqs {
		if strings.HasPrefix(r, serial+" ") {
			out = append(out, r)
		}
	}
	return out
}

// The identity fails after the first screenshot: no log is read, and the summary says the rest was not collected.
func TestLiveIdentityLostAfterScreenshotStopsLogs(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la := testutil.TempDir(t)
	h := newFlipProcessHost(42, adb.port(), []Process{
		{PID: 7811, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
	})
	h.after = []Process{
		{PID: 7812, Name: "qemu-system-x86_64.exe", Started: time.Now(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
	}
	c := liveOwnershipCollectorWithHost(t, adb, h, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la}, testutil.TempDir(t))
	writeRegistration(t, la, 7811, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 1 {
		t.Fatalf("running = %+v", c.running)
	}
	// the initial check and the screenshot's gate stay valid; the first log's gate sees the restarted instance
	h.flipAfter(2)
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	if dev := deviceReads(reqs, "emulator-20010"); len(dev) != 1 || !strings.Contains(dev[0], "screencap") {
		t.Errorf("device reads = %q, want only the screenshot", dev)
	}
	for _, r := range reqs {
		if strings.Contains(r, "getprop") || strings.Contains(r, "logcat") || strings.Contains(r, "dmesg") {
			t.Errorf("a log was read after the identity was lost: %q", r)
		}
	}
	out := strings.Join(c.lines, "\n")
	if !strings.Contains(out, "采集中途实例身份变了，后面的现场没有采") {
		t.Errorf("summary does not say the rest was not collected:\n%s", out)
	}
}

// The delayed frame rate sample rechecks the identity when it starts, not when it is queued: a restarted instance
// is not sampled and no request reaches the device.
func TestLiveIdentityLostBeforeFrameRateSkipsSample(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la := testutil.TempDir(t)
	h := newFlipProcessHost(42, adb.port(), []Process{
		{PID: 7821, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
	})
	h.after = []Process{
		{PID: 7822, Name: "qemu-system-x86_64.exe", Started: time.Now(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
	}
	c := liveOwnershipCollectorWithHost(t, adb, h, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la}, testutil.TempDir(t))
	writeRegistration(t, la, 7821, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	connsBefore, _ := adb.seen()
	h.flipNow()
	if err := c.frameRate(); err != nil {
		t.Fatal(err)
	}
	connsAfter, reqs := adb.seen()
	if connsAfter != connsBefore {
		t.Errorf("%d connections after the identity was lost, want 0: %q", connsAfter-connsBefore, reqs)
	}
	for _, r := range reqs {
		if strings.Contains(r, "SurfaceFlinger") {
			t.Errorf("the frame rate was sampled after the identity was lost: %q", r)
		}
	}
	if _, err := os.Stat(filepath.Join(c.stage, "fps", "mas_1.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an fps file was written after the identity was lost: %v", err)
	}
	out := strings.Join(c.lines, "\n")
	if !strings.Contains(out, "采集中途实例身份变了，后面的现场没有采") {
		t.Errorf("summary does not say the sample was not taken:\n%s", out)
	}
}

// The live sample and the capture helper's recording use the same statistics: the sample leaves a recording running, one
// that has not written its first line included, and does not start while someone else holds them.
func TestFrameRateSharesRecording(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la := testutil.TempDir(t)
	h := newFlipProcessHost(42, adb.port(), []Process{
		{PID: 7841, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
	})
	c := liveOwnershipCollectorWithHost(t, adb, h, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la}, testutil.TempDir(t))
	writeRegistration(t, la, 7841, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(c.root, root.LogsDir)
	putDiagnosticFile(t, filepath.Join(logs, "mas_1-fps.log"), "")
	sample := func() string {
		_, before := adb.seen()
		if err := c.frameRate(); err != nil {
			t.Fatal(err)
		}
		_, after := adb.seen()
		return strings.Join(after[len(before):], "\n")
	}
	if got := sample(); !strings.HasSuffix(got, frameRateCommand(frameRateSample, true)[0]) {
		t.Errorf("the recording in its first minute was not left running: %q", got)
	}
	lock, free, err := host.TryLock(framerate.LockPath(logs, "mas_1"))
	if err != nil || !free {
		t.Fatalf("the sample kept the lock: free=%t err=%v", free, err)
	}
	defer lock.Unlock()
	defer func(d time.Duration) { frameRateLockWait = d }(frameRateLockWait)
	frameRateLockWait = 50 * time.Millisecond
	if got := sample(); got != "" {
		t.Errorf("sampled while the statistics were in use: %q", got)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "mas_1：另一次帧率采样还没结束，跳过") {
		t.Errorf("the summary does not say so:\n%s", out)
	}
}

// With the identity holding, the reads are the same as before the gate: the same requests in the same order, then
// the frame rate sample's three.
func TestLiveIdentityHoldsReadsInOrder(t *testing.T) {
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	la := testutil.TempDir(t)
	h := newFlipProcessHost(42, adb.port(), []Process{
		{PID: 7831, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
	})
	c := liveOwnershipCollectorWithHost(t, adb, h, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la}, testutil.TempDir(t))
	writeRegistration(t, la, 7831, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	want := []string{
		"host:transport:emulator-20010",
		"emulator-20010 exec:screencap -p",
		"host-serial:emulator-20010:features",
		"host:transport:emulator-20010",
		"emulator-20010 shell,v2,raw:getprop",
		"host-serial:emulator-20010:features",
		"host:transport:emulator-20010",
		"emulator-20010 shell,v2,raw:dumpsys window",
		"host-serial:emulator-20010:features",
		"host:transport:emulator-20010",
		"emulator-20010 shell,v2:export ANDROID_LOG_TAGS=''; exec logcat '-d' '-b' 'crash'",
		"host-serial:emulator-20010:features",
		"host:transport:emulator-20010",
		"emulator-20010 shell,v2,raw:su 0 dmesg || dmesg",
		"host-serial:emulator-20010:features",
		"host:transport:emulator-20010",
		"emulator-20010 shell,v2,raw:dumpsys dropbox",
		"host-serial:emulator-20010:features",
		"host:transport:emulator-20010",
		"emulator-20010 shell,v2,raw:date '+%Y-%m-%d %H:%M:%S'",
	}
	if !slices.Equal(reqs, want) {
		t.Errorf("live requests changed:\ngot  %q\nwant %q", reqs, want)
	}
	if err := c.frameRate(); err != nil {
		t.Fatal(err)
	}
	_, reqs = adb.seen()
	wantExtra := []string{
		"host-serial:emulator-20010:features",
		"host:transport:emulator-20010",
		"emulator-20010 shell,v2,raw:" + frameRateCommand(frameRateSample, false)[0],
	}
	if extra := reqs[len(want):]; !slices.Equal(extra, wantExtra) {
		t.Errorf("frame rate requests changed:\ngot  %q\nwant %q", extra, wantExtra)
	}
	if _, err := os.Stat(filepath.Join(c.stage, "fps", "mas_1.txt")); err != nil {
		t.Errorf("the frame rate sample was not written: %v", err)
	}
}

// A classic qemu without a registration keeps its permit only while it holds the instance's run lock: once the
// lock is gone, the later reads stop.
func TestLiveIdentityLostRunLockStopsLogs(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the classic run lock is verified on Windows here")
	}
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	rootDir := testutil.TempDir(t)
	h := newFlipProcessHost(42, adb.port(), []Process{
		{PID: 7841, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
	})
	c := liveOwnershipCollectorWithHost(t, adb, h, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)}, rootDir)
	writeRunLock(t, rootDir, 1, 7841)
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 1 || c.running[0].pid != 7841 {
		t.Fatalf("running = %+v", c.running)
	}
	lock := filepath.Join(rootDir, root.AvdDir, root.AvdName(1)+".avd", "hardware-qemu.ini.lock")
	h.onFlip = func() { _ = os.RemoveAll(lock) }
	h.flipAfter(3) // the lock goes during the first log's gate, after the screenshot
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	if dev := deviceReads(reqs, "emulator-20010"); len(dev) != 1 || !strings.Contains(dev[0], "screencap") {
		t.Errorf("device reads = %q, want only the screenshot", dev)
	}
	out := strings.Join(c.lines, "\n")
	if !strings.Contains(out, "本实例的运行锁已经不在这个 qemu 手里") ||
		!strings.Contains(out, "采集中途实例身份变了，后面的现场没有采") {
		t.Errorf("summary does not explain the lost run lock:\n%s", out)
	}
}

// A new-engine instance keeps its permit only while the registration still names this root's instance directory.
func TestLiveIdentityLostRegistrationStopsLogs(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the new engine is Windows-only in this version")
	}
	adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
	guardDials(t, adb.port())
	rootDir := testutil.TempDir(t)
	h := newFlipProcessHost(42, adb.port(), []Process{
		{PID: 7851, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
	})
	c := liveOwnershipCollectorWithHost(t, adb, h, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)}, rootDir)
	c.engines[1] = engine.Next
	regDir := filepath.Join(rootDir, "runtime", "next", "localappdata", "Temp", "avd", "running")
	writeRegistrationIn(t, regDir, 7851, filepath.Join(rootDir, root.AvdDir, "mas_1.avd"), 20010)
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 1 || c.running[0].pid != 7851 {
		t.Fatalf("running = %+v", c.running)
	}
	reg := filepath.Join(regDir, "pid_7851.ini")
	h.onFlip = func() { _ = os.Remove(reg) }
	h.flipAfter(3) // the registration goes during the first log's gate, after the screenshot
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	if dev := deviceReads(reqs, "emulator-20010"); len(dev) != 1 || !strings.Contains(dev[0], "screencap") {
		t.Errorf("device reads = %q, want only the screenshot", dev)
	}
	out := strings.Join(c.lines, "\n")
	if !strings.Contains(out, "运行登记不再指向本实例目录") ||
		!strings.Contains(out, "采集中途实例身份变了，后面的现场没有采") {
		t.Errorf("summary does not explain the lost registration:\n%s", out)
	}
}
