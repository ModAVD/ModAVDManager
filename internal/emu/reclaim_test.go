//go:build windows

package emu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/instsettings"
)

// reclaimHooks replaces what reclaim does to a guest for one test.
type reclaimHooks struct {
	running  bool
	windowed bool
	// windowedUnknown: whether it ran with a window cannot be told.
	windowedUnknown bool
	calls           []string
	starts          []StartOptions
	// startAdopts: Start finds the instance already running (another task's boot).
	startAdopts bool
	// launcher: what a failed start names as the emulator.exe it ran (qemu not yet registered).
	launcher host.Process
	// rooted answers the running boot's root probe.
	rooted bool
	// expects are what each stop was told to expect (nil for none).
	expects []*host.Process
	// what the steps return
	startErr, preflightErr, trimErr, stopErr, compactErr error
	wait                                                 trimWaitResult
	marker                                               float64
	marked                                               bool
}

func (h *reclaimHooks) install(t *testing.T) {
	t.Helper()
	find, start, stop, trim, wait, compact, windowed, marker, preflight, hasRoot := reclaimFindQemu, reclaimStart, reclaimStop,
		reclaimTrim, reclaimWaitTrim, reclaimCompact, reclaimWindowed, reclaimMarker, reclaimPreflight, reclaimHasRoot
	t.Cleanup(func() {
		reclaimFindQemu, reclaimStart, reclaimStop, reclaimTrim, reclaimWaitTrim, reclaimCompact,
			reclaimWindowed, reclaimMarker, reclaimPreflight, reclaimHasRoot = find, start, stop, trim, wait, compact, windowed, marker, preflight, hasRoot
	})
	reclaimFindQemu = func(*Manager, int) (host.Process, bool, error) {
		h.calls = append(h.calls, "find")
		if h.running {
			return host.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe"}, true, nil
		}
		return host.Process{}, false, nil
	}
	reclaimWindowed = func(*Manager, int, host.Process) (bool, bool) {
		h.calls = append(h.calls, "windowed")
		return h.windowed, !h.windowedUnknown
	}
	reclaimPreflight = func(*Manager, context.Context, int, bool) error {
		h.calls = append(h.calls, "preflight")
		return h.preflightErr
	}
	reclaimStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		h.calls = append(h.calls, "start")
		h.starts = append(h.starts, opt)
		if h.startErr != nil {
			if h.launcher.PID == 0 {
				return nil, h.startErr
			}
			// A cancel after the launch: the launcher ran, qemu is not registered yet.
			return &StartResult{Launched: true, launcher: h.launcher}, h.startErr
		}
		if h.startAdopts {
			return &StartResult{}, nil
		}
		return &StartResult{Launched: true, qemu: host.Process{PID: 900, Created: 7}}, nil
	}
	reclaimStop = func(_ *Manager, ctx context.Context, _ int, expect *host.Process) ([]string, error) {
		h.calls = append(h.calls, "stop")
		h.expects = append(h.expects, expect)
		if ctx.Err() != nil {
			h.calls = append(h.calls, "stop-canceled")
		}
		return nil, h.stopErr
	}
	reclaimHasRoot = func(*Manager, context.Context, int) bool {
		h.calls = append(h.calls, "root")
		return h.rooted
	}
	reclaimTrim = func(_ *Manager, _ context.Context, i int) (*DiskTrimResult, error) {
		h.calls = append(h.calls, "trim")
		if h.trimErr != nil {
			return nil, h.trimErr
		}
		return &DiskTrimResult{Index: i, DiscardMaxBytes: 4096}, nil
	}
	reclaimWaitTrim = func(_ *Manager, _ context.Context, _ int, marker float64) trimWaitResult {
		h.calls = append(h.calls, fmt.Sprintf("wait %.1f", marker))
		return h.wait
	}
	reclaimCompact = func(_ *Manager, _ context.Context, i int, _ func(Progress)) (*DiskCompactResult, error) {
		h.calls = append(h.calls, "compact")
		if h.compactErr != nil {
			return nil, h.compactErr
		}
		return &DiskCompactResult{Index: i, FreedBytes: 1 << 30}, nil
	}
	reclaimMarker = func(*Manager, context.Context, int) (float64, bool) {
		h.calls = append(h.calls, "marker")
		return h.marker, h.marked
	}
}

func (h *reclaimHooks) trace() string { return strings.Join(h.calls, " ") }

// An instance that is off is booted headless, trimmed and waited for, shut down
// and compacted, and stays off.
func TestDiskReclaimStoppedInstance(t *testing.T) {
	h := &reclaimHooks{marked: true, marker: 12.5, wait: trimWaitResult{Confirmed: true}}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stopped || res.WasRunning || res.Restarted || !res.TrimConfirmed || res.TrimTimedOut ||
		res.TrimMessage != "" || res.DiscardMaxBytes != 4096 || res.Compact == nil || res.Compact.FreedBytes != 1<<30 {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find preflight start marker trim wait 12.5 stop compact" {
		t.Fatalf("steps: %s", got)
	}
	if len(h.starts) != 1 || !h.starts[0].Headless || h.starts[0].Window || !h.starts[0].noAutoTrim {
		t.Fatalf("start options %+v", h.starts)
	}
}

// A running instance is refused without Yes, and with it is trimmed, shut down,
// compacted and started again the way it ran (window or headless).
func TestDiskReclaimRunningNeedsYes(t *testing.T) {
	for _, windowed := range []bool{true, false} {
		h := &reclaimHooks{running: true, windowed: windowed, marked: true, marker: 7, wait: trimWaitResult{Confirmed: true}}
		h.install(t)
		m := New(managerTestRoot(t, 3), nil)
		if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); errs.CodeOf(err) != errs.Busy ||
			!strings.Contains(err.Error(), "--yes") {
			t.Fatalf("windowed %v without yes: %v", windowed, err)
		}
		if got := h.trace(); got != "find" {
			t.Fatalf("windowed %v asked nothing more: %s", windowed, got)
		}
		h.calls = nil
		res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
		if err != nil {
			t.Fatalf("windowed %v: %v", windowed, err)
		}
		if !res.WasRunning || !res.Restarted || res.Stopped {
			t.Fatalf("windowed %v result %+v", windowed, res)
		}
		if got := h.trace(); got != "find windowed preflight marker trim wait 7.0 stop compact start" {
			t.Fatalf("windowed %v steps: %s", windowed, got)
		}
		if len(h.starts) != 1 || h.starts[0].Window != windowed || h.starts[0].Headless != !windowed {
			t.Fatalf("windowed %v start options %+v", windowed, h.starts)
		}
	}
}

// Another task boots the instance between the look and this start: Start adopts
// that boot, and this call neither trims it nor shuts it down.
func TestDiskReclaimDoesNotStopBootStartedElsewhere(t *testing.T) {
	h := &reclaimHooks{startAdopts: true, marked: true}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if errs.CodeOf(err) != errs.Busy || res != nil {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if !strings.Contains(err.Error(), "别的任务") {
		t.Fatalf("err %v does not say whose boot it is", err)
	}
	if got := h.trace(); got != "find preflight start" {
		t.Fatalf("steps: %s", got)
	}
}

// Every stop is told which qemu this call answers for: the one found running, or
// the one its own start launched.
func TestDiskReclaimStopsOnlyItsOwnBoot(t *testing.T) {
	h := &reclaimHooks{running: true, marked: true}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	if len(h.expects) != 1 || h.expects[0] == nil || h.expects[0].PID != 4242 {
		t.Fatalf("running: expects %+v", h.expects)
	}

	h = &reclaimHooks{marked: true}
	h.install(t)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(h.expects) != 1 || h.expects[0] == nil || h.expects[0].PID != 900 {
		t.Fatalf("launched: expects %+v", h.expects)
	}
}

// A stop that kept another boot is busy, not a shutdown this reclaim did.
func TestReclaimStopKeptIsBusy(t *testing.T) {
	saved := qemuScan
	t.Cleanup(func() { qemuScan = saved })
	m := New(managerTestRoot(t, 3), nil)
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: {PID: 30, Created: 300}} }
	other := host.Process{PID: 31, Created: 301}
	if _, err := reclaimStop(m, t.Context(), 3, &other); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("err = %v", err)
	} else if d := errs.DetailsOf(err); d[errs.Reason] != "running" {
		t.Fatalf("details %v", d)
	}
}

// nextPlayInstance turns managerTestRoot's instance 3 into a Next Play one.
func nextPlayInstance(t *testing.T, m *Manager) *avd.Instance {
	t.Helper()
	markInstanceEngine(t, m, 3, engine.Next)
	in, err := m.instance(3)
	if err != nil {
		t.Fatal(err)
	}
	// avd.Instance.NextPlay reads the image from the sysdir.
	f, err := os.OpenFile(filepath.Join(in.Dir, "config.ini"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("image.sysdir.1=android-37.0\\google_apis_playstore\\x86_64\n"); err == nil {
		err = f.Close()
	} else {
		f.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	in, err = m.instance(3)
	if err != nil {
		t.Fatal(err)
	}
	if !in.NextPlay() {
		t.Fatalf("not a Play instance: %q", in.Config.Value("image.sysdir.1"))
	}
	return in
}

// A Next Play instance with KernelSU off boots without root: no boot for a reclaim
// that cannot run, only the offline compact, and the result says so.
func TestDiskReclaimNextPlayKernelSUOffStaysOff(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	in := nextPlayInstance(t, m)
	writeSettingsFile(t, in.Dir, "[guest]\nnext_kernelsu = \"off\"\n")
	h := &reclaimHooks{}
	h.install(t)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.ReclaimSkipped || res.ReclaimMessage == "" || res.Compact == nil || !res.Stopped || res.WasRunning ||
		res.TrimConfirmed || res.Restarted {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find compact" {
		t.Fatalf("steps: %s", got)
	}
}

// A running Next Play instance is judged by the root this boot really has, not by
// modavd.toml: without root there is no trim, but it is still compacted and
// started again.
func TestDiskReclaimNextPlayRunningWithoutRoot(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	in := nextPlayInstance(t, m)
	writeSettingsFile(t, in.Dir, "[guest]\nnext_kernelsu = \"off\"\n")
	h := &reclaimHooks{running: true, rooted: false}
	h.install(t)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.ReclaimSkipped || res.ReclaimMessage == "" || res.Compact == nil || !res.Restarted || res.Stopped ||
		res.TrimConfirmed {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find windowed root preflight stop compact start" {
		t.Fatalf("steps: %s", got)
	}
	if len(h.starts) != 1 || h.starts[0].noAutoTrim {
		t.Fatalf("restart options %+v: a boot without root may run its own trim", h.starts)
	}
}

// The next boot's setting says nothing about a running one: with the file off but
// root really there, the trim runs.
func TestDiskReclaimRunningJudgedByActualRoot(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	in := nextPlayInstance(t, m)
	writeSettingsFile(t, in.Dir, "[guest]\nnext_kernelsu = \"off\"\n")
	h := &reclaimHooks{running: true, rooted: true, marked: true, marker: 3, wait: trimWaitResult{Confirmed: true}}
	h.install(t)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.ReclaimSkipped || !res.TrimConfirmed {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find windowed root preflight marker trim wait 3.0 stop compact start" {
		t.Fatalf("steps: %s", got)
	}
}

// An engine without the disk tools is refused before anything boots.
func TestDiskReclaimUnsupportedEngineDoesNotBoot(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	markInstanceEngine(t, m, 3, engine.Kind("bogus"))
	h := &reclaimHooks{marked: true}
	h.install(t)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("err = %v", err)
	}
	if got := h.trace(); got != "" {
		t.Fatalf("touched something: %s", got)
	}
}

// A wait that hits its limit is reported, and the compaction still runs.
func TestDiskReclaimTrimTimeoutStillCompacts(t *testing.T) {
	h := &reclaimHooks{marked: true, wait: trimWaitResult{TimedOut: true}}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.TrimConfirmed || !res.TrimTimedOut || res.Compact == nil || !res.Stopped {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find preflight start marker trim wait 0.0 stop compact" {
		t.Fatalf("steps: %s", got)
	}
}

// Without a marker there is nothing to wait for.
func TestDiskReclaimNoMarkerDoesNotWait(t *testing.T) {
	h := &reclaimHooks{marked: false}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.TrimConfirmed || res.TrimMessage == "" || !res.Stopped {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find preflight start marker trim stop compact" {
		t.Fatalf("steps: %s", got)
	}
}

// A failed step ends the run there; an instance that was off is shut down again.
func TestDiskReclaimFailureStopsStoppedInstance(t *testing.T) {
	cases := []struct {
		name string
		set  func(*reclaimHooks)
		want string
	}{
		// A start canceled while another task's boot held the lock names no qemu:
		// there is nothing here to stop (it must not shut that boot down).
		{"start canceled without a qemu", func(h *reclaimHooks) {
			h.startErr = errs.Wrap(errs.Canceled, context.Canceled, "已取消")
		}, "find preflight start"},
		{"trim", func(h *reclaimHooks) { h.trimErr = errs.New(errs.Internal, "trim 失败") },
			"find preflight start marker trim stop"},
		{"stop", func(h *reclaimHooks) { h.stopErr = errs.New(errs.Internal, "关不掉") },
			"find preflight start marker trim wait 0.0 stop stop"},
		{"compact", func(h *reclaimHooks) { h.compactErr = errs.New(errs.Internal, "整理失败") },
			"find preflight start marker trim wait 0.0 stop compact"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &reclaimHooks{marked: true}
			c.set(h)
			h.install(t)
			m := New(managerTestRoot(t, 3), nil)
			if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); err == nil {
				t.Fatal("no error")
			}
			if got := h.trace(); got != c.want {
				t.Fatalf("steps: %s, want %s", got, c.want)
			}
		})
	}
}

// A start canceled after its launcher ran but before qemu registered is still this
// round's: the qemu that registers as that launcher's child is stopped, and only it.
func TestDiskReclaimCancelAfterLauncherStopsChildQemu(t *testing.T) {
	savedScan := qemuScan
	t.Cleanup(func() { qemuScan = savedScan })
	launcher := host.Process{PID: 30, Created: 300}
	q := host.Process{PID: 31, Created: 301, PPID: 30}
	scans := 0
	qemuScan = func([]int) map[int]host.Process {
		scans++
		if scans < 3 {
			return map[int]host.Process{}
		}
		return map[int]host.Process{3: q}
	}
	savedAlive := bootLauncherAlive
	bootLauncherAlive = func(host.Process) bool { return true }
	t.Cleanup(func() { bootLauncherAlive = savedAlive })
	setTestVar(t, &startingQemuWait, time.Second)
	setTestVar(t, &startingQemuPoll, time.Millisecond)

	h := &reclaimHooks{marked: true, launcher: launcher, startErr: errs.Wrap(errs.Canceled, context.Canceled, "已取消")}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("err = %v", err)
	}
	if len(h.expects) != 1 || h.expects[0] == nil || *h.expects[0] != q {
		t.Fatalf("expects %+v", h.expects)
	}
	if got := h.trace(); got != "find preflight start stop" {
		t.Fatalf("steps: %s", got)
	}
}

// A qemu that is not the launcher's child is not this call's: after the wait the
// launcher tree is ended instead, never the instance's current qemu.
func TestDiskReclaimCancelAfterLauncherLeavesForeignQemu(t *testing.T) {
	savedScan := qemuScan
	t.Cleanup(func() { qemuScan = savedScan })
	foreign := host.Process{PID: 41, Created: 401, PPID: 40}
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: foreign} }
	launcher := host.Process{PID: 30, Created: 300}
	savedAlive, savedKill := bootLauncherAlive, bootKillTree
	bootLauncherAlive = func(host.Process) bool { return true }
	var killed []host.Process
	bootKillTree = func(p host.Process) error { killed = append(killed, p); return nil }
	t.Cleanup(func() { bootLauncherAlive, bootKillTree = savedAlive, savedKill })
	setTestVar(t, &startingQemuWait, 20*time.Millisecond)
	setTestVar(t, &startingQemuPoll, time.Millisecond)

	h := &reclaimHooks{marked: true, launcher: launcher, startErr: errs.Wrap(errs.Canceled, context.Canceled, "已取消")}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("err = %v", err)
	}
	if len(h.expects) != 0 {
		t.Fatalf("stopped the instance's qemu by index: %+v", h.expects)
	}
	if len(killed) != 1 || killed[0] != launcher {
		t.Fatalf("killed %+v", killed)
	}
}

// The running instance is started again after a failed compaction; the failure
// stays the result's error.
func TestDiskReclaimRunningRestartedOnCompactFailure(t *testing.T) {
	h := &reclaimHooks{running: true, marked: true, compactErr: errs.New(errs.Internal, "整理失败")}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
	if errs.CodeOf(err) != errs.Internal || !res.Restarted || res.Compact != nil {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if got := h.trace(); got != "find windowed preflight marker trim wait 0.0 stop compact start" {
		t.Fatalf("steps: %s", got)
	}
	if len(h.starts) != 1 || h.starts[0].Window || !h.starts[0].Headless {
		t.Fatalf("restart options %+v", h.starts)
	}
}

// What the compact would surely refuse is refused before the instance is booted
// or shut down.
func TestDiskReclaimPreflightRefusal(t *testing.T) {
	refused := errs.New(errs.Unsupported, "数据盘所在卷是 exFAT")
	for _, running := range []bool{false, true} {
		h := &reclaimHooks{running: running, preflightErr: refused}
		h.install(t)
		m := New(managerTestRoot(t, 3), nil)
		opt := DiskReclaimOptions{Yes: true}
		res, err := m.DiskReclaim(t.Context(), 3, opt)
		if errs.CodeOf(err) != errs.Unsupported || res == nil {
			t.Fatalf("running %v: res %+v, err %v", running, res, err)
		}
		want := "find preflight"
		if running {
			want = "find windowed preflight"
		}
		if got := h.trace(); got != want {
			t.Fatalf("running %v steps: %s", running, got)
		}
	}
}

// When it cannot be told whether the instance ran with a window, it is brought
// back with one: the user at least sees it.
func TestDiskReclaimUnknownWindowStartsWindowed(t *testing.T) {
	h := &reclaimHooks{running: true, windowed: false, windowedUnknown: true, marked: true}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
	if err != nil || !res.Restarted {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if len(h.starts) != 1 || !h.starts[0].Window || h.starts[0].Headless {
		t.Fatalf("start options %+v", h.starts)
	}
}

// The preflight refuses before any boot or shutdown what the compact would
// surely refuse: a missing overlay, a snapshots directory, a non-journaled
// volume, and not even the minimum free space.
func TestReclaimPreflight(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	markInstanceEngine(t, m, 3, engine.Next)
	in, err := m.instance(3)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := requireDiskEngine(in, func(d engine.DiskOps) bool { return d.Compact }, "整理磁盘")
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	withVar(t, &volumeFileSystem, func(string) (string, error) { return "NTFS", nil })
	free := uint64(500 << 30)
	withVar(t, &hostDiskFree, func(string) (uint64, error) { return free, nil })

	if err := m.reclaimPreflight(t.Context(), 3, true); err != nil {
		t.Fatalf("a boot creates the overlay: %v", err)
	}
	if err := m.reclaimPreflight(t.Context(), 3, false); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("missing overlay: %v", err)
	}
	writeQcow2TestImage(t, overlay, 64<<30, 16)
	if err := m.reclaimPreflight(t.Context(), 3, false); err != nil {
		t.Fatalf("a plain overlay: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(in.Dir, "snapshots", "saved"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.reclaimPreflight(t.Context(), 3, false); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "快照") {
		t.Fatalf("snapshots: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(in.Dir, "snapshots")); err != nil {
		t.Fatal(err)
	}
	withVar(t, &volumeFileSystem, func(string) (string, error) { return "exFAT", nil })
	if err := m.reclaimPreflight(t.Context(), 3, false); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "NTFS") {
		t.Fatalf("exFAT: %v", err)
	}
	withVar(t, &volumeFileSystem, func(string) (string, error) { return "NTFS", nil })
	free = 1 << 30
	if err := m.reclaimPreflight(t.Context(), 3, false); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "可用空间") {
		t.Fatalf("no space: %v", err)
	}
}

// A boot marked as a reclaim boot leaves the automatic trim to reclaim, which does its own.
func TestAfterBootNextNoAutoTrim(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fakeNextQemu(t)
	fastDebloatWait(t)
	f := &nextBootFake{discard: 4096}
	m.ADB.Exec = f.exec
	run := func(ctx context.Context) {
		t.Helper()
		if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}
	run(t.Context()) // the first setup: its fresh disk is not trimmed
	if n := f.count("sm idle-maint run"); n != 0 {
		t.Fatalf("the first setup trimmed %d times", n)
	}
	run(withoutAutoTrim(t.Context()))
	if n := f.count("sm idle-maint run"); n != 0 {
		t.Fatalf("a reclaim boot trimmed %d times itself", n)
	}
	run(t.Context())
	if n := f.count("sm idle-maint run"); n != 1 {
		t.Fatalf("a normal later boot trimmed %d times, want 1", n)
	}
}

// ---- the vold wait -------------------------------------------------------------------

// voldLog is one line in logcat's -v monotonic format.
func voldLog(at float64, pid, tid int, msg string) string {
	return fmt.Sprintf("%10.3f %4d %4d I vold    : %s", at, pid, tid, msg)
}

func TestTrimLogStateOf(t *testing.T) {
	parse := func(lines ...string) []voldLine { return parseVoldTrimLog(strings.Join(lines, "\n")) }
	cases := []struct {
		name   string
		lines  []voldLine
		marker float64
		want   trimLogState
		msg    string
	}{
		{"trimmed", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trimmed 4096 bytes on /data in 1000ms")), 10, trimLogDone, ""},
		{"zero bytes", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trimmed 0 bytes on /data in 0ms")), 10, trimLogDone, ""},
		{"failed", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trim failed on /data: Input/output error")), 10, trimLogFailed, "Trim failed on /data: Input/output error"},
		{"before the marker", parse(voldLog(5, 1, 2, "Starting trim of /data"),
			voldLog(6, 1, 2, "Trimmed 4096 bytes on /data in 1000ms")), 10, trimLogPending, ""},
		{"another mount", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trimmed 4096 bytes on /cache in 1000ms")), 10, trimLogPending, ""},
		{"another thread", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 3, 4, "Trimmed 4096 bytes on /data in 1000ms")), 10, trimLogPending, ""},
		{"overlapping rounds, the last", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(12, 3, 4, "Starting trim of /data"), voldLog(13, 3, 4, "Trimmed 4096 bytes on /data in 500ms")), 10, trimLogDone, ""},
		{"maintenance ended without a result", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "idle maintenance completed")), 10, trimLogFailed, "vold 的空闲维护结束了，但没有 /data 的回收结果"},
		{"maintenance ended before any start", parse(voldLog(10, 1, 2, "idle maintenance completed")), 10, trimLogPending, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, msg := trimLogStateOf(c.lines, c.marker)
			if got != c.want || msg != c.msg {
				t.Fatalf("= %v %q, want %v %q", got, msg, c.want, c.msg)
			}
		})
	}
}

// guestAnswers answers the guest commands of the wait through the reclaimGuest hook.
type guestAnswers struct {
	cmds []string
	// answer gets the command and its number (1 for the first) and returns adb's result.
	answer func(cmd string, n int) adb.Result
}

func (g *guestAnswers) install(t *testing.T) {
	t.Helper()
	guest := reclaimGuest
	t.Cleanup(func() { reclaimGuest = guest })
	reclaimGuest = func(_ *Manager, _ context.Context, _ int, command string) adb.Result {
		g.cmds = append(g.cmds, command)
		return g.answer(command, len(g.cmds))
	}
}

func countPrefix(cmds []string, prefix string) int {
	n := 0
	for _, c := range cmds {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func fastReclaimWait(t *testing.T) {
	t.Helper()
	limit, every := reclaimWaitLimit, reclaimWaitEvery
	reclaimWaitLimit, reclaimWaitEvery = 50*time.Millisecond, time.Millisecond
	t.Cleanup(func() { reclaimWaitLimit, reclaimWaitEvery = limit, every })
}

// The marker is taken in logcat's own clock: a log line written and read back.
// When that fails, /proc/uptime is the fallback.
func TestGuestMarker(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(cmd string, n int) adb.Result {
		switch {
		case strings.Contains(cmd, "reclaim-marker"):
			if n != 1 {
				t.Fatalf("marker asked again after a good answer: %q", cmd)
			}
			return adb.Result{Code: 0, Out: "  12.345  101  202 I ModAVD  : reclaim-marker\n"}
		case cmd == "cat /proc/uptime":
			return adb.Result{Code: 0, Out: "99.5 400.0\n"}
		}
		t.Fatalf("command %q", cmd)
		return adb.Result{}
	}}
	g.install(t)
	if at, ok := m.guestMarker(t.Context(), 3); !ok || at != 12.345 {
		t.Fatalf("marker = %v %v", at, ok)
	}

	g = &guestAnswers{answer: func(cmd string, _ int) adb.Result {
		if strings.Contains(cmd, "reclaim-marker") {
			return adb.Result{Code: 1}
		}
		if cmd == "cat /proc/uptime" {
			return adb.Result{Code: 0, Out: "99.5 400.0\n"}
		}
		t.Fatalf("command %q", cmd)
		return adb.Result{}
	}}
	g.install(t)
	if at, ok := m.guestMarker(t.Context(), 3); !ok || at != 99.5 {
		t.Fatalf("fallback marker = %v %v", at, ok)
	}
}

func TestWaitTrimDone(t *testing.T) {
	fastReclaimWait(t)
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(cmd string, n int) adb.Result {
		if !strings.HasPrefix(cmd, `logcat -d -t 1000 -v monotonic -b main,system -s "vold:*"`) {
			t.Fatalf("command %q", cmd)
		}
		if n == 1 {
			return adb.Result{Code: 0, Out: voldLog(10, 1, 2, "Starting trim of /data") + "\n"}
		}
		return adb.Result{Code: 0, Out: voldLog(10, 1, 2, "Starting trim of /data") + "\n" +
			voldLog(11, 1, 2, "Trimmed 4096 bytes on /data in 900ms") + "\n"}
	}}
	g.install(t)
	if got := m.waitTrimDone(t.Context(), 3, 9); !got.Confirmed || got.TimedOut || got.Message != "" {
		t.Fatalf("wait = %+v after %v", got, g.cmds)
	}
	if n := countPrefix(g.cmds, "logcat"); n != 2 {
		t.Fatalf("logcat polls = %d, want 2", n)
	}
}

func TestWaitTrimDoneTimeout(t *testing.T) {
	fastReclaimWait(t)
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(string, int) adb.Result { return adb.Result{Code: 0, Out: "nothing\n"} }}
	g.install(t)
	got := m.waitTrimDone(t.Context(), 3, 9)
	if !got.TimedOut || got.Confirmed || got.Message != "" {
		t.Fatalf("wait = %+v", got)
	}
}

func TestWaitTrimDoneCanceled(t *testing.T) {
	fastReclaimWait(t)
	reclaimWaitEvery = 10 * time.Millisecond
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(string, int) adb.Result { return adb.Result{Code: 0, Out: "nothing\n"} }}
	g.install(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
	defer cancel()
	if got := m.waitTrimDone(ctx, 3, 9); got.Confirmed || got.TimedOut {
		t.Fatalf("wait = %+v", got)
	}
}

// The off path uses Start's own progress, the on path has a final restart,
// and an unrooted offline instance uses the entire bar for just the compact.
func TestReclaimBarThroughDiskReclaim(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		running, noRoot, fail bool
		want                  string
	}{
		{"off", false, false, false, "reclaim_boot reclaim_trim reclaim_wait reclaim_stop reclaim_compact done"},
		{"on", true, false, false, "reclaim_trim reclaim_wait reclaim_stop reclaim_compact reclaim_restart done"},
		{"compact only", false, true, false, "reclaim_compact done"},
		{"running without root", true, true, false, "reclaim_stop reclaim_compact reclaim_restart done"},
		{"failed rewrite", false, true, true, "reclaim_compact"},
		{"restored after failure", true, false, true, "reclaim_trim reclaim_wait reclaim_stop reclaim_compact reclaim_restart"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &reclaimHooks{running: tc.running, marked: true, wait: trimWaitResult{Confirmed: true}}
			if tc.fail {
				h.compactErr = fmt.Errorf("rewrite failed")
			}
			h.install(t)
			m := New(managerTestRoot(t, 3), nil)
			if tc.noRoot {
				in := nextPlayInstance(t, m)
				writeSettingsFile(t, in.Dir, "[guest]\nnext_kernelsu = \"off\"\n")
			}
			originalStart := reclaimStart
			reclaimStart = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
				if opt.Progress == nil {
					t.Fatal("missing nested start progress")
				}
				opt.Progress(Progress{Step: "boot", Done: 250, Total: 1000})
				opt.Progress(Progress{Step: "done", Done: 1000, Total: 1000})
				return originalStart(m, ctx, i, opt)
			}
			originalCompact := reclaimCompact
			reclaimCompact = func(m *Manager, ctx context.Context, i int, send func(Progress)) (*DiskCompactResult, error) {
				if send == nil {
					t.Fatal("missing compact progress")
				}
				send(Progress{Done: 45, Total: 100})
				return originalCompact(m, ctx, i, send)
			}
			var events []Progress
			_, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true, Progress: func(p Progress) { events = append(events, p) }})
			if (err != nil) != tc.fail {
				t.Fatalf("err %v", err)
			}
			wantSteps := len(strings.Fields(strings.TrimSuffix(tc.want, " done")))
			var steps []string
			last := -1
			sawCompact := false
			for _, p := range events {
				if p.Total != progressTotal || p.Done < last || (p.Done == p.Total) != (p.Step == "done") {
					t.Fatalf("bad event %+v after %d", p, last)
				}
				last = p.Done
				if len(steps) == 0 || steps[len(steps)-1] != p.Step {
					steps = append(steps, p.Step)
				}
				if p.Step != "done" && !strings.Contains(p.Message, fmt.Sprintf("第 %d/%d 步：", len(steps), wantSteps)) {
					t.Fatalf("unnumbered step %+v", p)
				}
				if p.Step == "reclaim_compact" && p.StepPercent == 45 {
					sawCompact = true
					if p.Done == 0 || p.Done == p.Total || (wantSteps == 1 && p.Done != 450) {
						t.Fatalf("compact not mapped: %+v", p)
					}
				}
			}
			if !sawCompact || strings.Join(steps, " ") != tc.want || events[0].Done != 0 {
				t.Fatalf("steps %q, events %+v", steps, events)
			}
		})
	}
}
