//go:build windows

package emu

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// windowFakes replaces the process / window side of the window program for one test.
type windowFakes struct {
	find      func(uint32) (host.Process, bool)
	image     func(host.Process) (string, error)
	cmdline   func(host.Process) ([]string, error)
	waited    func(host.Process, time.Duration) bool
	kill      func(host.Process) error
	exited    func(host.Process, time.Duration) bool
	exitCode  func(host.Process) (uint32, bool)
	alive     func(host.Process) bool
	spawn     func(string, []string, host.StartOptions) (host.Process, error)
	shown     func(uint32) (bool, int, error)
	setWindow func(uint32, bool) (int, error)
}

func (f *windowFakes) install(t *testing.T) {
	t.Helper()
	saved := []any{windowProgramFind, windowProgramImagePath, windowProgramCommandLine, windowProgramWaited,
		windowProgramKill, windowProgramExited, windowProgramExitCode, windowProgramAlive, windowProgramSpawn,
		windowProgramWindowsShown, setWindowProgramWindowsVisible}
	t.Cleanup(func() {
		windowProgramFind, windowProgramImagePath, windowProgramCommandLine, windowProgramWaited =
			saved[0].(func(uint32) (host.Process, bool)), saved[1].(func(host.Process) (string, error)),
			saved[2].(func(host.Process) ([]string, error)), saved[3].(func(host.Process, time.Duration) bool)
		windowProgramKill, windowProgramExited, windowProgramExitCode, windowProgramAlive =
			saved[4].(func(host.Process) error), saved[5].(func(host.Process, time.Duration) bool),
			saved[6].(func(host.Process) (uint32, bool)), saved[7].(func(host.Process) bool)
		windowProgramSpawn = saved[8].(func(string, []string, host.StartOptions) (host.Process, error))
		windowProgramWindowsShown = saved[9].(func(uint32) (bool, int, error))
		setWindowProgramWindowsVisible = saved[10].(func(uint32, bool) (int, error))
	})
	if f.find != nil {
		windowProgramFind = f.find
	}
	if f.image != nil {
		windowProgramImagePath = f.image
	}
	if f.cmdline != nil {
		windowProgramCommandLine = f.cmdline
	}
	if f.waited != nil {
		windowProgramWaited = f.waited
	}
	if f.kill != nil {
		windowProgramKill = f.kill
	}
	if f.exited != nil {
		windowProgramExited = f.exited
	}
	if f.exitCode != nil {
		windowProgramExitCode = f.exitCode
	}
	if f.alive != nil {
		windowProgramAlive = f.alive
	}
	if f.spawn != nil {
		windowProgramSpawn = f.spawn
	}
	if f.shown != nil {
		windowProgramWindowsShown = f.shown
	}
	if f.setWindow != nil {
		setWindowProgramWindowsVisible = f.setWindow
	}
}

// windowProgramFor is a fake window program process of instance i, started at.
func windowProgramFor(i int, started time.Time) host.Process {
	p := fakeProcessAt(4242, started)
	p.Name = windowProgramName
	return p
}

// validWindowRecord writes the record of p, belonging to the boot of engine process q, and makes
// the fakes answer for a real window program of instance i on console.
func validWindowRecord(t *testing.T, m *Manager, i int, p host.Process, console int, q host.Process) {
	t.Helper()
	if err := m.writeWindowRecord(i, windowRecord{PID: p.PID, Created: p.Created, Engine: string(engine.Next),
		QemuPID: q.PID, QemuCreated: q.Created}); err != nil {
		t.Fatal(err)
	}
	exe := windowProgramExe(m.Root)
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := windowProgramArgs(root.AvdName(i), console, 20391)
	f := &windowFakes{
		find:    func(pid uint32) (host.Process, bool) { return p, pid == p.PID },
		image:   func(host.Process) (string, error) { return exe, nil },
		cmdline: func(host.Process) ([]string, error) { return args, nil },
	}
	f.install(t)
}

// TestWindowProgramVerification: a record counts only when the process behind it is still our
// window program of this instance: PID and creation time, path, @mas_<i>, -fishtank <console>, and
// a start not before the engine's.
func TestWindowProgramVerification(t *testing.T) {
	base := time.Now().Add(-time.Minute)
	engineProc := fakeProcessAt(900, base)
	for _, tc := range []struct {
		name  string
		edit  func(m *Manager, i int, p host.Process, rec *windowRecord, f *windowFakes)
		found bool
	}{
		{name: "valid", found: true},
		{name: "record of another engine", edit: func(_ *Manager, _ int, _ host.Process, rec *windowRecord, _ *windowFakes) {
			rec.Engine = string(engine.Classic)
		}},
		{name: "no creation time", edit: func(_ *Manager, _ int, _ host.Process, rec *windowRecord, _ *windowFakes) {
			rec.Created = 0
		}},
		{name: "PID reused", edit: func(_ *Manager, _ int, _ host.Process, rec *windowRecord, _ *windowFakes) {
			rec.Created++
		}},
		{name: "process gone", edit: func(_ *Manager, _ int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.find = func(uint32) (host.Process, bool) { return host.Process{}, false }
		}},
		{name: "another executable", edit: func(m *Manager, _ int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.image = func(host.Process) (string, error) {
				return filepath.Join(m.Root.RuntimeSDK(), "emulator", "other.exe"), nil
			}
		}},
		{name: "unreadable executable path", edit: func(_ *Manager, _ int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.image = func(host.Process) (string, error) { return "", os.ErrPermission }
		}},
		{name: "another avd", edit: func(_ *Manager, i int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.cmdline = func(host.Process) ([]string, error) {
				return windowProgramArgs(root.AvdName(i+1), 21060, 20391), nil
			}
		}},
		{name: "another console", edit: func(_ *Manager, i int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.cmdline = func(host.Process) ([]string, error) {
				return windowProgramArgs(root.AvdName(i), 21099, 20391), nil
			}
		}},
		{name: "unreadable command line", edit: func(_ *Manager, _ int, _ host.Process, _ *windowRecord, f *windowFakes) {
			f.cmdline = func(host.Process) ([]string, error) { return nil, os.ErrPermission }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := nextInstance(t, m)
			console := m.Root.Ports().Console(i)
			p := windowProgramFor(i, base.Add(time.Second))
			validWindowRecord(t, m, i, p, console, engineProc)
			rec, _ := m.readWindowRecord(i)
			f := &windowFakes{
				find:    func(uint32) (host.Process, bool) { return p, true },
				image:   func(host.Process) (string, error) { return windowProgramExe(m.Root), nil },
				cmdline: func(host.Process) ([]string, error) { return windowProgramArgs(root.AvdName(i), console, 20391), nil },
			}
			if tc.edit != nil {
				tc.edit(m, i, p, &rec, f)
				if err := m.writeWindowRecord(i, rec); err != nil {
					t.Fatal(err)
				}
			}
			f.install(t)
			q := engineProc
			if _, ok := m.windowProgramOf(i, &q); ok != tc.found {
				t.Fatalf("windowProgramOf = %v, want %v", ok, tc.found)
			}
		})
	}
}

// TestWindowProgramStartedBeforeEngineRejected: a PID that names a process clearly older than
// the engine is not this instance's window program (PID reuse).
func TestWindowProgramStartedBeforeEngineRejected(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	base := time.Now().Add(-time.Minute)
	p := windowProgramFor(i, base)
	q := fakeProcessAt(900, base.Add(3*time.Second))
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	if _, ok := m.windowProgramOf(i, &q); ok {
		t.Fatal("a process older than the engine was taken for its window program")
	}
}

// TestWindowedBootStartsWindowProgram: a windowed boot of the new engine starts the window
// program with the verified arguments and environment, records it, and never starts a second one.
func TestWindowedBootStartsWindowProgram(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	p := windowProgramFor(i, time.Now())
	writeWindowProgramExe(t, m)
	writeWindowProgramLibs(t, m)
	exe := windowProgramExe(m.Root)
	want := []string{"@mas_6", "-fishtank", strconv.Itoa(m.Root.Ports().Console(i)), "-adb-server-port", "20391", "-verbose"}
	f := &windowFakes{
		find:    func(uint32) (host.Process, bool) { return host.Process{}, false },
		exited:  func(host.Process, time.Duration) bool { return false },
		image:   func(host.Process) (string, error) { return exe, nil },
		cmdline: func(host.Process) ([]string, error) { return want, nil },
	}
	var spawns int
	var gotExe string
	var gotArgs []string
	var gotOpts host.StartOptions
	f.spawn = func(exe string, args []string, opt host.StartOptions) (host.Process, error) {
		spawns++
		gotExe, gotArgs, gotOpts = exe, args, opt
		return p, nil
	}
	f.install(t)

	if _, ok := m.startWindowProgram(context.Background(), inst, q); !ok {
		t.Fatal("the window program was not started")
	}
	if spawns != 1 {
		t.Fatalf("spawns = %d", spawns)
	}
	if gotExe != exe {
		t.Errorf("exe = %s, want %s", gotExe, exe)
	}
	if !slices.Equal(gotArgs, want) {
		t.Errorf("args = %q, want %q", gotArgs, want)
	}
	if gotOpts.Dir != windowProgramDir(m.Root) {
		t.Errorf("working directory = %q, want the engine directory %q", gotOpts.Dir, windowProgramDir(m.Root))
	}
	if !gotOpts.NoErrorDialogs {
		t.Error("the window program was started without NoErrorDialogs")
	}
	local, tmp := nextEngineEnvDirs(m.Root)
	for key, want := range map[string]string{
		"LOCALAPPDATA": local, "ANDROID_TMP": tmp, "ANDROID_ADB_SERVER_PORT": "20391",
	} {
		if v, ok := lastEnv(gotOpts.Env, key); !ok || v != want {
			t.Errorf("%s = %q %v, want %q", key, v, ok, want)
		}
	}
	rec, ok := m.readWindowRecord(i)
	if !ok || rec.PID != p.PID || rec.Created != p.Created || rec.Engine != string(engine.Next) {
		t.Errorf("record = %+v %v", rec, ok)
	}
	if rec.QemuPID != q.PID || rec.QemuCreated != q.Created {
		t.Errorf("record does not name the boot of %d/%d: %+v", q.PID, q.Created, rec)
	}

	// The recorded process verifies: a second request starts nothing.
	savedFind := windowProgramFind
	windowProgramFind = func(uint32) (host.Process, bool) { return p, true }
	defer func() { windowProgramFind = savedFind }()
	if _, ok := m.startWindowProgram(context.Background(), inst, q); !ok || spawns != 1 {
		t.Fatalf("started again: ok=%v spawns=%d", ok, spawns)
	}
}

// TestWindowProgramFailuresOnlyWarn: a missing program, a spawn error and one that exits at once are
// warnings; the boot goes on.
func TestWindowProgramFailuresOnlyWarn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, m *Manager, f *windowFakes)
		want  string
	}{
		{name: "missing executable", setup: func(*testing.T, *Manager, *windowFakes) {}, want: "不存在"},
		{name: "spawn fails", setup: func(t *testing.T, m *Manager, f *windowFakes) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			f.spawn = func(string, []string, host.StartOptions) (host.Process, error) {
				return host.Process{}, os.ErrPermission
			}
		}, want: "没起来"},
		{name: "exits at once", setup: func(t *testing.T, m *Manager, f *windowFakes) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			f.spawn = func(string, []string, host.StartOptions) (host.Process, error) {
				return windowProgramFor(6, time.Now()), nil
			}
			f.exited = func(host.Process, time.Duration) bool { return true }
			f.exitCode = func(host.Process) (uint32, bool) { return 3, true }
		}, want: "马上退出"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := opsTestManager(t)
			i := nextInstance(t, m)
			inst, _ := m.instance(i)
			f := &windowFakes{}
			tc.setup(t, m, f)
			f.install(t)
			if _, ok := m.startWindowProgram(context.Background(), inst, fakeProcessAt(900, time.Now().Add(-time.Minute))); ok {
				t.Fatal("reported a running window program")
			}
			msgs := strings.Join(logs.Messages(), "\n")
			if !strings.Contains(msgs, tc.want) {
				t.Fatalf("warnings %q do not contain %q", msgs, tc.want)
			}
			if _, ok := m.readWindowRecord(i); ok {
				t.Error("a failed window program was recorded")
			}
		})
	}
}

// TestWindowProgramEarlyExitQuotesOnlyThisLaunch: the warning after a window
// program exits at once quotes only what this launch wrote. An old log is not
// this failure's; with no new output it says so (and the exit code) instead.
func TestWindowProgramEarlyExitQuotesOnlyThisLaunch(t *testing.T) {
	for _, tc := range []struct {
		name, old, added, want, notWant string
	}{
		{name: "no new output", old: "old failure\n", want: "窗口程序没有留下输出", notWant: "old failure"},
		{name: "new output", old: "old failure\n", added: "new failure\n", want: "new failure", notWant: "old failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := opsTestManager(t)
			i := nextInstance(t, m)
			inst, _ := m.instance(i)
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			if tc.old != "" {
				writeTestFile(t, m.windowLogPath(i), tc.old)
			}
			f := &windowFakes{
				spawn: func(string, []string, host.StartOptions) (host.Process, error) {
					if tc.added != "" {
						fh, err := os.OpenFile(m.windowLogPath(i), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
						if err != nil {
							t.Fatal(err)
						}
						if _, err := fh.WriteString(tc.added); err != nil {
							t.Fatal(err)
						}
						if err := fh.Close(); err != nil {
							t.Fatal(err)
						}
					}
					return windowProgramFor(i, time.Now()), nil
				},
				exited:   func(host.Process, time.Duration) bool { return true },
				exitCode: func(host.Process) (uint32, bool) { return 7, true },
			}
			f.install(t)
			if _, ok := m.startWindowProgram(context.Background(), inst, fakeProcessAt(900, time.Now().Add(-time.Minute))); ok {
				t.Fatal("reported a running window program")
			}
			msgs := strings.Join(logs.Messages(), "\n")
			if !strings.Contains(msgs, "退出码 7") || !strings.Contains(msgs, tc.want) {
				t.Errorf("warnings %q do not contain the exit code and %q", msgs, tc.want)
			}
			if strings.Contains(msgs, tc.notWant) {
				t.Errorf("warnings %q quote the old log %q", msgs, tc.notWant)
			}
		})
	}
}

func writeWindowProgramExe(t *testing.T, m *Manager) {
	t.Helper()
	writeTestFile(t, windowProgramExe(m.Root), "fake")
}

// writeWindowProgramLibs creates every DLL the window program imports directly at the place the
// classic engine keeps it.
func writeWindowProgramLibs(t *testing.T, m *Manager) {
	t.Helper()
	for _, rel := range m.Root.WindowProgramLayout().RequiredFiles()[1:] {
		writeTestFile(t, filepath.Join(windowProgramDir(m.Root), filepath.FromSlash(rel)), "fake")
	}
}

// dropWindowProgramLib removes one DLL, to see the check refuse the start.
func dropWindowProgramLib(t *testing.T, m *Manager, name string) {
	t.Helper()
	for _, rel := range m.Root.WindowProgramLayout().RequiredFiles()[1:] {
		if filepath.Base(rel) == name {
			if err := os.Remove(filepath.Join(windowProgramDir(m.Root), filepath.FromSlash(rel))); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("%s is not in the window runtime", name)
}

// TestAttachWindowToRunningNext: window show on a running headless new instance starts the window
// program, and a second show reuses it.
func TestAttachWindowToRunningNext(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	savedScan := qemuScan
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	defer func() { qemuScan = savedScan }()

	p := windowProgramFor(i, time.Now())
	console := m.Root.Ports().Console(i)
	exe := windowProgramExe(m.Root)
	wantArgs := windowProgramArgs(root.AvdName(i), console, 20391)
	var spawns int
	f := &windowFakes{
		find:    func(uint32) (host.Process, bool) { return host.Process{}, false },
		exited:  func(host.Process, time.Duration) bool { return false },
		image:   func(host.Process) (string, error) { return exe, nil },
		cmdline: func(host.Process) ([]string, error) { return wantArgs, nil },
		spawn:   func(string, []string, host.StartOptions) (host.Process, error) { spawns++; return p, nil },
		shown:   func(uint32) (bool, int, error) { return true, 2, nil },
		setWindow: func(pid uint32, visible bool) (int, error) {
			if pid != p.PID || !visible {
				t.Fatalf("set window pid=%d visible=%v", pid, visible)
			}
			return 2, nil
		},
	}
	f.install(t)
	writeWindowProgramExe(t, m)
	writeWindowProgramLibs(t, m)

	res, err := m.SetWindowVisible(context.Background(), i, true)
	if err != nil || res.Windows != 2 || spawns != 1 {
		t.Fatalf("show: %+v %v, spawns %d", res, err, spawns)
	}
	// The record now verifies: show again does not spawn.
	savedFind := windowProgramFind
	windowProgramFind = func(uint32) (host.Process, bool) { return p, true }
	defer func() { windowProgramFind = savedFind }()
	if res, err := m.SetWindowVisible(context.Background(), i, true); err != nil || res.Windows != 2 || spawns != 1 {
		t.Fatalf("show again: %+v %v, spawns %d", res, err, spawns)
	}
}

// TestBootWindowClosingNext: a closed window program window during a boot counts as the instance
// closing itself, not as a crashed emulator.
func TestBootWindowClosingNext(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	p := windowProgramFor(i, time.Now().Add(-time.Minute))
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	f := &windowFakes{
		find:  func(uint32) (host.Process, bool) { return p, true },
		alive: func(host.Process) bool { return true },
		shown: func(uint32) (bool, int, error) { return false, 0, nil },
	}
	f.install(t)
	if !m.bootWindowClosingFor(i, q) {
		t.Error("a window program without its window is not seen as closing")
	}
	windowProgramWindowsShown = func(uint32) (bool, int, error) { return true, 1, nil }
	if m.bootWindowClosingFor(i, q) {
		t.Error("a window program with its window is seen as closing")
	}
	// No record: nothing is claimed.
	os.Remove(m.windowRecordPath(i))
	if m.bootWindowClosingFor(i, q) {
		t.Error("closing claimed without a window program")
	}
	// The classic engine keeps going through its own event: no close event, not closing.
	classic := New(managerTestRoot(t, 1), nil)
	if classic.bootWindowClosingFor(1, q) {
		t.Error("classic boot reported closing without its event")
	}
}

// TestWindowRecordOfAnotherBootIsNotClosing: a record left by another boot (same window
// program PID, another engine creation time) is not this round's close; nothing is claimed and
// the record is dropped.
func TestWindowRecordOfAnotherBootIsNotClosing(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	p := windowProgramFor(i, time.Now().Add(-time.Minute))
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	rec, ok := m.readWindowRecord(i)
	if !ok {
		t.Fatal("no record")
	}
	rec.QemuCreated++ // the same PID, a later boot
	if err := m.writeWindowRecord(i, rec); err != nil {
		t.Fatal(err)
	}
	f := &windowFakes{
		find:  func(uint32) (host.Process, bool) { return p, true },
		alive: func(host.Process) bool { return true },
		shown: func(uint32) (bool, int, error) { return false, 0, nil },
	}
	f.install(t)
	if m.bootWindowClosingFor(i, q) {
		t.Error("a record of another boot was taken for this round's close")
	}
	if _, ok := m.readWindowRecord(i); ok {
		t.Error("the record of another boot was left behind")
	}
}

// TestStartNextWindowCloseIsCanceled: a window closed during the boot of a new-engine
// instance is a normal shutdown: the start is canceled, not reported as a failed launch.
func TestStartNextWindowCloseIsCanceled(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.ADB.Exec = fakeAdbInProcess
	i := nextInstance(t, m)
	writeTestFile(t, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd", "modavd.toml"), "[guest]\nnext_kernelsu = \"off\"\n")
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, 21060, false, "")

	savedFind, savedWaitFind, savedScan, savedGuest := startFindQemu, waitBootFindQemu, qemuScan, guestBootRead
	t.Cleanup(func() {
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead = savedFind, savedWaitFind, savedScan, savedGuest
	})
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	guestBootRead = func(int, bool) (bool, string, bool) { return true, "", false }

	p := windowProgramFor(i, time.Now())
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	f := &windowFakes{
		find:  func(uint32) (host.Process, bool) { return p, true },
		alive: func(host.Process) bool { return true },
		shown: func(uint32) (bool, int, error) { return false, 0, nil },
	}
	f.install(t)
	savedGrace := windowProgramWindowGrace
	windowProgramWindowGrace = 0
	defer func() { windowProgramWindowGrace = savedGrace }()

	_, err := m.Start(context.Background(), i, StartOptions{Window: true, NoBridge: true, Timeout: time.Minute})
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("start after the window closed: %v, want canceled", err)
	}
}

// TestWindowProgramLateExitIsNotAClose: a window program that exits after the start probe with
// a failure code is not a user close: nothing is claimed, the warning names it, and its record is
// dropped. A normal exit (code 0) is the safe shutdown a close starts.
func TestWindowProgramLateExitIsNotAClose(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    uint32
		read    bool
		closing bool
	}{
		{name: "crashed", code: 3, read: true},
		{name: "normal exit", code: 0, read: true, closing: true},
		{name: "exit code unreadable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := opsTestManager(t)
			i := nextInstance(t, m)
			q := fakeProcessAt(900, time.Now().Add(-time.Minute))
			p := windowProgramFor(i, time.Now().Add(-time.Minute))
			validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
			f := &windowFakes{
				find:     func(uint32) (host.Process, bool) { return host.Process{}, false },
				exitCode: func(host.Process) (uint32, bool) { return tc.code, tc.read },
			}
			f.install(t)
			if got := m.bootWindowClosingFor(i, q); got != tc.closing {
				t.Fatalf("bootWindowClosingFor = %v, want %v", got, tc.closing)
			}
			_, left := m.readWindowRecord(i)
			if left != tc.closing {
				// A close keeps the record for the shutdown to settle; a failure drops it.
				t.Errorf("record left = %v after closing = %v", left, tc.closing)
			}
			warned := strings.Contains(strings.Join(logs.Messages(), "\n"), "窗口程序")
			if warned != !tc.closing {
				t.Errorf("warned = %v (closing = %v): %q", warned, tc.closing, logs.Messages())
			}
		})
	}
}

// TestStartNextWindowProgramLateExitKeepsBoot: the window program exits (with a failure) after
// the start probe while qemu runs on. The boot is not canceled: the start succeeds with a
// warning, the setup marker was still there when the exit was seen, and the instance is headless.
func TestStartNextWindowProgramLateExitKeepsBoot(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.ADB.Exec = fakeAdbInProcess
	i := nextInstance(t, m)
	writeTestFile(t, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd", "modavd.toml"), "[guest]\nnext_kernelsu = \"off\"\n")
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, 21060, false, "")

	savedFind, savedWaitFind, savedScan, savedGuest := startFindQemu, waitBootFindQemu, qemuScan, guestBootRead
	t.Cleanup(func() {
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead = savedFind, savedWaitFind, savedScan, savedGuest
	})
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }

	gone := false
	probes := 0
	markerAtProbe := false
	guestBootRead = func(int, bool) (bool, string, bool) {
		probes++
		if probes == 1 {
			// The window program exits during the boot, after the launch probe.
			_, markerAtProbe = m.readSetupMarker(i)
			gone = true
			return false, "", false
		}
		return true, "", false
	}

	p := windowProgramFor(i, time.Now())
	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	f := &windowFakes{
		find: func(pid uint32) (host.Process, bool) {
			if gone {
				return host.Process{}, false
			}
			return p, pid == p.PID
		},
		alive:    func(host.Process) bool { return true },
		shown:    func(uint32) (bool, int, error) { return false, 0, nil },
		exitCode: func(host.Process) (uint32, bool) { return 3, true },
	}
	f.install(t)

	// This round's setup marker, naming q: the late window exit must not clear it.
	if err := m.writeSetupMarker(i, setupMarker{QemuPID: q.PID, QemuCreated: q.Created,
		ValidUntil: time.Now().Add(time.Hour).Unix(), AliveMS: readyClockMS(), Round: "round-late-window"}); err != nil {
		t.Fatal(err)
	}

	res, err := m.Start(context.Background(), i, StartOptions{Window: true, NoBridge: true, Timeout: time.Minute})
	if errs.CodeOf(err) == errs.Busy {
		t.Skipf("ports of instance %d are in use on this machine: %v", i, err)
	}
	if err != nil {
		t.Fatalf("start after the window program exited: %v", err)
	}
	if !markerAtProbe {
		t.Error("the setup marker was gone when the window program's exit was seen")
	}
	warned := false
	for _, w := range res.Warnings {
		warned = warned || strings.Contains(w, "窗口程序")
	}
	if !warned {
		t.Errorf("no warning that the window program did not run: %q", res.Warnings)
	}
	if res.Instance.Window {
		t.Error("the instance is marked windowed although the window program exited")
	}
	if _, ok := m.readWindowRecord(i); ok {
		t.Error("the record of the dead window program was left behind")
	}
}

// TestStartNextHeadlessIgnoresOldWindowRecord: the last boot's window finished its shutdown
// itself and left its record. The next headless boot must not take that record for this round's
// close: it boots on, keeps its setup marker and drops the record.
func TestStartNextHeadlessIgnoresOldWindowRecord(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.ADB.Exec = fakeAdbInProcess
	i := nextInstance(t, m)
	writeTestFile(t, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd", "modavd.toml"), "[guest]\nnext_kernelsu = \"off\"\n")
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, 21060, false, "")

	savedFind, savedWaitFind, savedScan, savedGuest := startFindQemu, waitBootFindQemu, qemuScan, guestBootRead
	t.Cleanup(func() {
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead = savedFind, savedWaitFind, savedScan, savedGuest
	})
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	markerAtProbe := false
	guestBootRead = func(int, bool) (bool, string, bool) {
		_, markerAtProbe = m.readSetupMarker(i)
		return true, "", false
	}

	// The record of the last boot: its window program has exited.
	old := windowProgramFor(i, time.Now().Add(-time.Hour))
	if err := m.writeWindowRecord(i, windowRecord{PID: old.PID, Created: old.Created,
		Engine: string(engine.Next), QemuPID: 4321, QemuCreated: old.Created}); err != nil {
		t.Fatal(err)
	}
	f := &windowFakes{find: func(uint32) (host.Process, bool) { return host.Process{}, false }}
	f.install(t)

	// This round's setup marker, naming q: the boot poll must leave it alone.
	if err := m.writeSetupMarker(i, setupMarker{QemuPID: q.PID, QemuCreated: q.Created,
		ValidUntil: time.Now().Add(time.Hour).Unix(), AliveMS: readyClockMS(), Round: "round-old-window"}); err != nil {
		t.Fatal(err)
	}

	_, err := m.Start(context.Background(), i, StartOptions{Window: false, NoBridge: true, Timeout: time.Minute})
	if errs.CodeOf(err) == errs.Busy {
		t.Skipf("ports of instance %d are in use on this machine: %v", i, err)
	}
	if err != nil {
		t.Fatalf("headless start after an old window record: %v", err)
	}
	if !markerAtProbe {
		t.Error("the setup marker was gone before the boot was read")
	}
	if _, ok := m.readWindowRecord(i); ok {
		t.Error("the old window record was left behind")
	}
}

// TestSettleWindowProgramKillsOnlyRecordedPID: after the engine, the window program gets a wait to
// exit by itself; one that does not is ended by the recorded PID (and nothing is scanned for).
func TestSettleWindowProgramKillsOnlyRecordedPID(t *testing.T) {
	for _, tc := range []struct {
		name        string
		waited      bool
		createdSame bool
		kill        bool
	}{
		{name: "exits by itself", waited: true},
		{name: "does not exit", waited: false, createdSame: true, kill: true},
		{name: "record names another process", waited: false, createdSame: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := nextInstance(t, m)
			q := fakeProcessAt(900, time.Now().Add(-time.Minute))
			p := windowProgramFor(i, time.Now())
			validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
			if !tc.createdSame {
				p.Created++
			}
			var killed []host.Process
			f := &windowFakes{
				find:   func(uint32) (host.Process, bool) { return p, true },
				waited: func(host.Process, time.Duration) bool { return tc.waited },
				kill: func(got host.Process) error {
					killed = append(killed, got)
					return nil
				},
			}
			f.install(t)
			m.settleWindowProgram(i, q, time.Second, nil)
			if tc.kill {
				if len(killed) != 1 || killed[0].PID != p.PID {
					t.Fatalf("killed %v, want only pid %d", killed, p.PID)
				}
			} else if len(killed) != 0 {
				t.Fatalf("killed %v", killed)
			}
			if _, ok := m.readWindowRecord(i); ok {
				t.Error("the record was left behind")
			}
		})
	}
}

// TestWindowTargetClassicIsQemuPID: the classic engine's window target stays its qemu process.
func TestWindowTargetClassicIsQemuPID(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	p := host.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe"}
	pid, windowed, known := m.windowTargetOf(1, p)
	if pid != p.PID || windowed || !known {
		t.Fatalf("windowTargetOf = %d %v %v", pid, windowed, known)
	}
}

// TestWindowProgramCheck: the start check needs fishtank.exe and every DLL it imports directly, each
// where the classic engine keeps it.
func TestWindowProgramCheck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, m *Manager)
		want  string
	}{
		{name: "missing executable", setup: func(*testing.T, *Manager) {}, want: "这个安装里没有窗口程序"},
		{name: "missing root library", setup: func(t *testing.T, m *Manager) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			dropWindowProgramLib(t, m, "MSVCP140.dll")
		}, want: "窗口程序缺库"},
		{name: "missing Qt library", setup: func(t *testing.T, m *Manager) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			dropWindowProgramLib(t, m, "Qt6WebEngineCoreAndroidEmu.dll")
		}, want: filepath.Join("lib64", "qt", "lib", "Qt6WebEngineCoreAndroidEmu.dll")},
		{name: "all there", setup: func(t *testing.T, m *Manager) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := opsTestManager(t)
			tc.setup(t, m)
			err := windowProgramProblem(m.Root)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("problem = %v, want %q", err, tc.want)
			}
			if errs.CodeOf(err) != errs.NotReady {
				t.Errorf("code = %s, want not_ready", errs.CodeOf(err))
			}
		})
	}
}

// TestWindowProgramNotStartedWhenIncomplete: without fishtank.exe or with one DLL missing nothing is
// started, and the warning names what is missing.
func TestWindowProgramNotStartedWhenIncomplete(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, m *Manager)
		want  string
	}{
		{name: "missing executable", setup: func(*testing.T, *Manager) {}, want: "这个安装里没有窗口程序"},
		{name: "missing library", setup: func(t *testing.T, m *Manager) {
			writeWindowProgramExe(t, m)
			writeWindowProgramLibs(t, m)
			dropWindowProgramLib(t, m, "VCRUNTIME140.dll")
		}, want: "窗口程序缺库"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := opsTestManager(t)
			i := nextInstance(t, m)
			inst, err := m.instance(i)
			if err != nil {
				t.Fatal(err)
			}
			tc.setup(t, m)
			spawned := false
			f := &windowFakes{spawn: func(string, []string, host.StartOptions) (host.Process, error) {
				spawned = true
				return windowProgramFor(i, time.Now()), nil
			}}
			f.install(t)
			if _, ok := m.startWindowProgram(context.Background(), inst, fakeProcessAt(900, time.Now().Add(-time.Minute))); ok {
				t.Fatal("reported a running window program")
			}
			if spawned {
				t.Fatal("started the window program although it cannot run")
			}
			if msgs := strings.Join(logs.Messages(), "\n"); !strings.Contains(msgs, tc.want) {
				t.Fatalf("warnings %q do not contain %q", msgs, tc.want)
			}
		})
	}
}

// TestWindowProgramEnv: the child gets the classic engine's Qt directories in front of PATH and the
// plugin / WebEngine lookups of its layout; the manager's own environment is not changed.
func TestWindowProgramEnv(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	origPath := `C:\Windows\system32;C:\Windows`
	t.Setenv("PATH", origPath)
	env, err := m.windowProgramEnv(i)
	if err != nil {
		t.Fatal(err)
	}
	dir := windowProgramDir(m.Root)
	wantPath := strings.Join([]string{dir, filepath.Join(dir, "lib64"), filepath.Join(dir, "lib64", "qt", "lib")}, ";") +
		";" + origPath
	if got, ok := lastEnv(env, "PATH"); !ok || got != wantPath {
		t.Errorf("PATH = %q %v, want %q", got, ok, wantPath)
	}
	for key, want := range map[string]string{
		"QT_PLUGIN_PATH":              filepath.Join(dir, "lib64", "qt", "plugins"),
		"QT_QPA_PLATFORM_PLUGIN_PATH": filepath.Join(dir, "lib64", "qt", "plugins", "platforms"),
		"QTWEBENGINEPROCESS_PATH":     filepath.Join(dir, "lib64", "qt", "bin", "QtWebEngineProcess.exe"),
		"QTWEBENGINE_RESOURCES_PATH":  filepath.Join(dir, "lib64", "qt", "resources"),
		"QTWEBENGINE_LOCALES_PATH":    filepath.Join(dir, "lib64", "qt", "translations", "qtwebengine_locales"),
	} {
		if got, ok := lastEnv(env, key); !ok || got != want {
			t.Errorf("%s = %q %v, want %q", key, got, ok, want)
		}
	}
	// The title-bar rotation callback of the window program needs the same context the
	// classic engine gets: which executable handles it, the root and the instance.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"MODAVD_CLI":            exe,
		"MODAVD_ROOT":           m.Root.Dir,
		"MODAVD_INSTANCE_INDEX": strconv.Itoa(i),
	} {
		if got, ok := lastEnv(env, key); !ok || got != want {
			t.Errorf("%s = %q %v, want %q", key, got, ok, want)
		}
	}
	// The manager's own process keeps its environment: only the child's env list was changed.
	for _, key := range []string{"QT_PLUGIN_PATH", "QTWEBENGINE_RESOURCES_PATH", "QTWEBENGINEPROCESS_PATH"} {
		if got := os.Getenv(key); got != "" {
			t.Errorf("%s leaked into the manager's own environment: %q", key, got)
		}
	}
	if got := os.Getenv("PATH"); got != origPath {
		t.Errorf("the manager's PATH changed: %q", got)
	}
}

// TestWindowShowWithoutWindowProgram: asking to show a new instance's window when the window program
// cannot run is an error that names the reason, not a silent "no windows".
func TestWindowShowWithoutWindowProgram(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	savedScan := qemuScan
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	defer func() { qemuScan = savedScan }()
	f := &windowFakes{find: func(uint32) (host.Process, bool) { return host.Process{}, false }}
	f.install(t)
	_, err := m.SetWindowVisible(context.Background(), i, true)
	if err == nil || !strings.Contains(err.Error(), "这个安装里没有窗口程序") {
		t.Fatalf("show without a window program: %v", err)
	}
}

func TestStopAlreadyOfflineTracesVerifiedWindowOnly(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	savedScan := qemuScan
	qemuScan = func([]int) map[int]host.Process { return nil }
	t.Cleanup(func() { qemuScan = savedScan })
	path := filepath.Join(m.Root.LogsDir(), root.AvdName(i)+"-shutdown-timing.log")
	q := fakeProcessAt(900, time.Now().Add(-time.Minute))
	p := windowProgramFor(i, time.Now())

	assertStop := func() {
		t.Helper()
		res, err := m.Stop(t.Context(), i, StopOptions{})
		if err != nil || res.Method != "already_offline" || res.PID != 0 || res.Synced {
			t.Fatalf("offline stop: %+v %v", res, err)
		}
	}
	assertStop()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("no-window stop wrote a trace: %v", err)
	}

	validWindowRecord(t, m, i, p, m.Root.Ports().Console(i), q)
	f := &windowFakes{
		find: func(uint32) (host.Process, bool) { return p, true },
		waited: func(got host.Process, wait time.Duration) bool {
			if got.PID != p.PID || got.Created != p.Created || wait <= 0 {
				t.Fatalf("wrong recorded window: %+v (%v)", got, wait)
			}
			return true
		},
		kill: func(host.Process) error { t.Fatal("already exited window was killed"); return nil },
	}
	f.install(t)
	assertStop()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	trace := string(got)
	for _, want := range []string{"phase=stop qemu-already-offline", "phase=window start",
		"phase=window done", "phase=stop return method=already_offline ok=true"} {
		if !strings.Contains(trace, want) {
			t.Errorf("trace missing %q: %s", want, trace)
		}
	}
	if strings.Contains(trace, "phase=svc ") || strings.Contains(trace, "phase=sync ") {
		t.Fatalf("offline trace claimed guest commands: %s", trace)
	}
}
