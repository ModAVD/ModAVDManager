//go:build windows

package emu

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/win"
	"modavd/internal/win/wintest"
)

// nextOverlayFixture is the overlay fixture of a new-engine instance whose window program is a stand-in process of
// its own (a Qt main window and a side toolbar, none of them the engine's).
func nextOverlayFixture(t *testing.T) (f *overlayFixture, wpProc host.Process, wp *wintest.Emulator) {
	t.Helper()
	f = newOverlayFixture(t)
	if err := f.m.Root.EditInstanceMeta(f.i, func(meta *jsonord.Obj) error {
		meta.Set("engine", jsonord.NewString(string(engine.Next)))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wp = wintest.Start(t)
	var ok bool
	wpProc, ok = host.FindProcess(wp.PID)
	if !ok {
		t.Fatal("the stand-in window program was not found")
	}
	rec := windowRecord{PID: wpProc.PID, Created: wpProc.Created, Engine: string(engine.Next),
		QemuPID: f.q.PID, QemuCreated: f.q.Created}
	if err := f.m.writeWindowRecord(f.i, rec); err != nil {
		t.Fatal(err)
	}
	console := f.m.windowConsole(f.i, &f.q)
	withVar(t, &windowProgramImagePath, func(host.Process) (string, error) { return windowProgramExe(f.m.Root), nil })
	withVar(t, &windowProgramCommandLine, func(host.Process) ([]string, error) {
		return []string{"@" + root.AvdName(f.i), "-fishtank", strconv.Itoa(console)}, nil
	})
	f.run = f.newRun()
	return f, wpProc, wp
}

// The new engine's cover goes over its window program's windows (the main window; no side toolbar), and the mark keeps
// the qemu in its header (the boot watch that gives the windows back belongs to it) and the window program in each
// window entry. The windows are given back when the setup is done.
func TestOverlayRunCoversTheWindowProgramOfTheNewEngine(t *testing.T) {
	f, wpProc, wp := nextOverlayFixture(t)
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	f.start()
	f.waitFor("the window program's main window disabled", 10*time.Second, func() bool { return !win.IsWindowEnabled(wp.Main) })
	if !win.IsWindowEnabled(wp.Tool) {
		t.Error("the side toolbar of the window program was disabled")
	}
	mark, ok := f.m.readOverlayMark(f.i)
	if !ok || mark.QemuPID != f.q.PID || mark.QemuCreated != f.q.Created {
		t.Fatalf("mark %+v %v: the header must name the qemu", mark, ok)
	}
	if len(mark.Windows) != 1 || mark.Windows[0].QemuPID != wpProc.PID || mark.Windows[0].QemuCreated != wpProc.Created {
		t.Errorf("mark windows %+v: want the window program's main window", mark.Windows)
	}

	f.boot.Store(&[2]bool{true, true})
	f.record(func(r *readyRecord) { r.Done = true })
	if c := f.wait("setup done", 5*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if !win.IsWindowEnabled(wp.Main) {
		t.Error("the window program's main window was not given back")
	}
}

// The window program runs but its main window shows later: nothing is covered before, and the cover (and the disabled
// windows) come once it is there, within the limit.
func TestOverlayRunWaitsForTheWindowProgramWindow(t *testing.T) {
	f, _, wp := nextOverlayFixture(t)
	var there atomic.Bool
	withVar(t, &windowProgramWindows, func(pid uint32) ([]uintptr, error) {
		if !there.Load() {
			return nil, nil
		}
		return win.WindowProgramWindows(pid)
	})
	withVar(t, &overlayWindowWait, 5*time.Second)
	unlock := lockStart(t, f.m, f.i)
	f.start()
	time.Sleep(700 * time.Millisecond)
	early := !win.IsWindowEnabled(wp.Main) || f.ended.Load()
	there.Store(true)
	covered := false
	for deadline := time.Now().Add(5 * time.Second); !covered && time.Now().Before(deadline); {
		covered = !win.IsWindowEnabled(wp.Main)
		time.Sleep(20 * time.Millisecond)
	}
	unlock()
	code := f.wait("end", 8*time.Second)
	if early {
		t.Errorf("before the window: enabled %v ended %v", win.IsWindowEnabled(wp.Main), f.ended.Load())
	}
	if !covered {
		t.Error("the window was not covered after it appeared")
	}
	if code != 0 {
		t.Errorf("exit code %d", code)
	}
}

// A window program that never shows a window: one line, the overlay ends, the boot goes on (its start lock is still
// held, the window untouched, no mark written).
func TestOverlayRunWithoutAWindowGoesOnWithoutTheCover(t *testing.T) {
	f, _, wp := nextOverlayFixture(t)
	withVar(t, &windowProgramWindows, func(uint32) ([]uintptr, error) { return nil, nil })
	withVar(t, &overlayWindowWait, 1500*time.Millisecond)
	logs := &logx.Collector{}
	f.run.log = logx.New(logs.Sink())
	unlock := lockStart(t, f.m, f.i)
	defer unlock()
	f.start()
	if c := f.wait("no window", 8*time.Second); c != 0 {
		t.Errorf("exit code %d", c)
	}
	if !win.IsWindowEnabled(wp.Main) {
		t.Error("a window was touched")
	}
	if _, ok := f.m.readOverlayMark(f.i); ok {
		t.Error("a mark was written")
	}
	if !f.m.lockHeld(f.i, "start") {
		t.Error("the boot's start lock was released")
	}
	warned := 0
	for _, msg := range logs.Messages() {
		if strings.Contains(msg, "没有出现窗口") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("%d warnings, want 1: %q", warned, logs.Messages())
	}
}

// A cover over the window program disables the window program's windows, asks the boot watch of the qemu (not of the
// window program) before it disables anything, and names both in the mark.
func TestKeeperCoversTheWindowProgramUnderTheQemusWatch(t *testing.T) {
	m, i := opsTestInstance(t)
	qemu, _ := startSleeper(t)
	wp, _ := startSleeper(t)
	me, _ := host.FindProcess(uint32(os.Getpid()))
	logs := &logx.Collector{}
	ops := newFakeOverlayWindows(wp.PID, 901, 902)
	for _, h := range []uintptr{901, 902} {
		ops.enabled[h] = true
	}
	var mu sync.Mutex
	var asked []host.Process
	k := newWindowKeeper(m, i, ops, logx.New(logs.Sink()), "round-1", me, func(q host.Process) bool {
		mu.Lock()
		asked = append(asked, q)
		mu.Unlock()
		return q.PID == qemu.PID
	})
	t.Cleanup(func() { k.Close("test end", time.Second) })
	k.Engine(qemu)
	k.Track(wp, handlesOf(901, 902))
	k.Decide()
	eventually(t, "both windows disabled", 3*time.Second, func() bool { return !ops.Enabled(901) && !ops.Enabled(902) })
	mu.Lock()
	if len(asked) == 0 {
		t.Error("the guardian was never asked")
	}
	for _, q := range asked {
		if q.PID != qemu.PID {
			t.Errorf("the guardian was asked about the process %d, not the qemu %d", q.PID, qemu.PID)
		}
	}
	mu.Unlock()
	mark, ok := m.readOverlayMark(i)
	if !ok || mark.QemuPID != qemu.PID || mark.QemuCreated != qemu.Created {
		t.Fatalf("mark %+v %v: the header must name the qemu", mark, ok)
	}
	if len(mark.Windows) != 2 {
		t.Fatalf("mark windows %+v", mark.Windows)
	}
	for _, w := range mark.Windows {
		if w.QemuPID != wp.PID || w.QemuCreated != wp.Created {
			t.Errorf("window entry %+v does not name the window program", w)
		}
	}
	k.Close("test", 2*time.Second)
	if !ops.Enabled(901) || !ops.Enabled(902) {
		t.Error("the windows were not given back")
	}
}

// A window program whose identity is not whole is not touched (no creation time): one warning of its own.
func TestKeeperNeedsTheWindowProgramsWholeIdentity(t *testing.T) {
	m, i := opsTestInstance(t)
	qemu, _ := startSleeper(t)
	wp, _ := startSleeper(t)
	me, _ := host.FindProcess(uint32(os.Getpid()))
	logs := &logx.Collector{}
	ops := newFakeOverlayWindows(wp.PID, 903)
	ops.enabled[903] = true
	k := newWindowKeeper(m, i, ops, logx.New(logs.Sink()), "round-1", me, nil)
	t.Cleanup(func() { k.Close("test end", time.Second) })
	k.Engine(qemu)
	k.Track(win.Process{PID: wp.PID}, handlesOf(903))
	k.Decide()
	time.Sleep(700 * time.Millisecond)
	if ops.calls != 0 || !ops.Enabled(903) {
		t.Fatalf("a window was disabled for a window program whose identity is not whole: %d calls", ops.calls)
	}
	warned := 0
	for _, msg := range logs.Messages() {
		if strings.Contains(msg, "读不到窗口程序进程的创建时间") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("%d warnings, want 1: %q", warned, logs.Messages())
	}
}
