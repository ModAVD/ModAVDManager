//go:build linux && amd64

package emu

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	emuwindow "modavd/internal/emu/window"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// linuxWindow stands in for the window program of a running headless instance. No process is started or ended.
type linuxWindow struct {
	q, p    host.Process
	running bool
	spawned int
	killed  []uint32
	exits   bool // the program ends right after its start
}

func linuxWindowTest(t *testing.T) (*Manager, int, *linuxWindow) {
	t.Helper()
	t.Setenv("DISPLAY", ":1")
	m, i := stockInstance(t)
	// PIDs above the kernel's limit: no real process can have them.
	w := &linuxWindow{q: host.Process{PID: 1 << 23, Name: "qemu-system-x86_64", Created: 1000},
		p: host.Process{PID: 1<<23 + 1, Name: root.LinuxWindowProgramName, Created: 2000}}
	setTestVar(t, &qemuScan, func([]int) map[int]host.Process { return map[int]host.Process{i: w.q} })
	setTestVar(t, &windowProgramFind, func(pid uint32) (host.Process, bool) { return w.p, w.running && pid == w.p.PID })
	setTestVar(t, &windowProgramImagePath, func(host.Process) (string, error) { return emuwindow.Exe(m.Root), nil })
	setTestVar(t, &windowProgramCommandLine, func(host.Process) ([]string, error) {
		return emuwindow.Args(root.AvdName(i), m.Root.Ports().Console(i), 0), nil
	})
	setTestVar(t, &windowProgramExited, func(host.Process, time.Duration) bool { return w.exits })
	setTestVar(t, &windowProgramWaited, func(host.Process, time.Duration) bool { return !w.running })
	setTestVar(t, &windowProgramExitCode, func(host.Process) (uint32, bool) { return 1, true })
	setTestVar(t, &windowProgramSpawn, func(string, []string, host.StartOptions) (host.Process, error) {
		w.spawned++
		w.running = !w.exits
		return w.p, nil
	})
	setTestVar(t, &windowProgramKill, func(p host.Process) error {
		w.killed = append(w.killed, p.PID)
		w.running = false
		return nil
	})
	setTestVar(t, &raiseWindow, func(uint32, bool) (bool, error) {
		t.Error("asked Linux to raise a window")
		return false, nil
	})
	return m, i, w
}

func installLinuxWindow(t *testing.T, m *Manager) {
	t.Helper()
	layout := m.Root.WindowProgramLayout()
	for _, file := range layout.RequiredFiles() {
		path := filepath.Join(layout.Dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLinuxWindowShowAndDetach(t *testing.T) {
	m, i, w := linuxWindowTest(t)
	if _, err := m.SetWindowVisible(t.Context(), i, true); errs.CodeOf(err) != errs.NotReady || w.spawned != 0 {
		t.Fatalf("without a window program: %v, started %d", err, w.spawned)
	}
	installLinuxWindow(t, m)
	logs := &logx.Collector{}
	m = m.withLog(logs.Sink())
	if res, err := m.Detach(t.Context(), i); err != nil || res.Detached || len(w.killed) != 0 {
		t.Fatalf("detach without a window: %+v %v, ended %v", res, err, w.killed)
	}
	for range 2 { // the second one finds the window of the first
		if res, err := m.SetWindowVisible(t.Context(), i, true); err != nil || res.Windows != 1 || !res.Visible || w.spawned != 1 {
			t.Fatalf("show: %+v %v, started %d", res, err, w.spawned)
		}
	}
	if res, err := m.RaiseWindow(t.Context(), i); err != nil || res.Windows != 1 || w.spawned != 1 {
		t.Fatalf("raise: %+v %v, started %d", res, err, w.spawned)
	}
	if warnings := logs.Messages(); len(warnings) != 0 {
		t.Errorf("unexpected warnings: %q", warnings)
	}
	if _, err := m.SetWindowVisible(t.Context(), i, false); errs.CodeOf(err) != errs.Unsupported || !strings.Contains(errs.As(err).Advice, "detach") || !w.running {
		t.Fatalf("hide: %v, window running %v", err, w.running)
	}
	if res, err := m.Detach(t.Context(), i); err != nil || !res.Detached || !slices.Equal(w.killed, []uint32{w.p.PID}) {
		t.Fatalf("detach: %+v %v, ended %v", res, err, w.killed)
	}
	if m.bootWindowClosingFor(i, w.q) {
		t.Fatal("a detached window counts as closing the instance")
	}
	if res, err := m.SetWindowVisible(t.Context(), i, true); err != nil || res.Windows != 1 || w.spawned != 2 || len(w.killed) != 1 {
		t.Fatalf("show again: %+v %v, started %d, ended %v", res, err, w.spawned, w.killed)
	}
}

// TestLinuxDetachKeepsForeignProcess: a record whose PID now belongs to something else is not acted on.
func TestLinuxDetachKeepsForeignProcess(t *testing.T) {
	m, i, w := linuxWindowTest(t)
	installLinuxWindow(t, m)
	if _, err := m.SetWindowVisible(t.Context(), i, true); err != nil {
		t.Fatal(err)
	}
	w.p.Created++
	if res, err := m.Detach(t.Context(), i); err != nil || res.Detached || len(w.killed) != 0 {
		t.Fatalf("detach: %+v %v, ended %v", res, err, w.killed)
	}
}

func TestLinuxWindowThatDoesNotStart(t *testing.T) {
	m, i, w := linuxWindowTest(t)
	installLinuxWindow(t, m)
	w.exits = true
	if res, err := m.SetWindowVisible(t.Context(), i, true); errs.CodeOf(err) != errs.NotReady || res != nil {
		t.Fatalf("show: %+v %v", res, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.SetWindowVisible(ctx, i, true); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("canceled: %v", err)
	}
}

func TestLinuxWindowNeedsX11(t *testing.T) {
	m, i, w := linuxWindowTest(t)
	installLinuxWindow(t, m)
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	if caps := engineCaps(engine.Next); caps.WindowShow || caps.WindowDetach {
		t.Fatalf("declared without a display: %+v", caps)
	}
	before := treeContent(t, m.Root.Dir)
	_, show := m.SetWindowVisible(t.Context(), i, true)
	_, detach := m.Detach(t.Context(), i)
	if errs.CodeOf(show) != errs.Unsupported || errs.CodeOf(detach) != errs.Unsupported || w.spawned != 0 || len(w.killed) != 0 {
		t.Fatalf("show %v, detach %v, started %d, ended %v", show, detach, w.spawned, w.killed)
	}
	if after := treeContent(t, m.Root.Dir); len(after) != len(before) {
		t.Fatal("a refused call wrote to the root")
	}
}
