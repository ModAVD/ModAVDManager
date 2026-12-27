package emu

import (
	"context"
	"time"

	emuboot "modavd/internal/emu/boot"
	emuwindow "modavd/internal/emu/window"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

// startedBoot is one boot this process launched: how to recognize it later.
type startedBoot struct {
	index    int
	qemu     host.Process // the qemu this round launched or saw
	launcher host.Process // the emulator.exe this round started, named until qemu registers
}

// names: q is the process of this boot. A recorded qemu is the same judgement Stop uses for one boot
// (differentBootProcess). Only the launcher recorded: q is its child and not older than it, as setupMarker.matches
// judges a marker written at the launch.
func (b startedBoot) names(q host.Process) bool {
	if q.PID == 0 || q.Created == 0 {
		return false
	}
	if b.qemu.PID != 0 {
		return !differentBootProcess(b.qemu, q)
	}
	return b.launcher.PID != 0 && b.launcher.Created != 0 && q.PPID == b.launcher.PID && q.Created >= b.launcher.Created
}

// bootLauncherAlive and bootKillTree are how a launcher that never registered its qemu is judged and ended; tests
// replace them.
var (
	bootLauncherAlive = func(p host.Process) bool { return p.Alive() }
	bootKillTree      = host.KillTree
)

// waitLauncherQemu waits (bounded) for the qemu the launcher of b starts, and hands it to stop only when the
// registration names it as that launcher's child (startedBoot.names): never a stop of whatever runs as the
// instance now. A launcher that registers none is ended by its own tree after the wait; the returned error is
// that kill's. Whether stop ended the qemu is the stop's own to report.
func (m *Manager) waitLauncherQemu(ctx context.Context, b startedBoot, stop func(context.Context, host.Process)) error {
	deadline := time.Now().Add(startingQemuWait)
	stopRegistered := func() bool {
		q, running, err := m.qemuOf(b.index)
		if err != nil || !running || !b.names(q) {
			return false
		}
		stop(ctx, q)
		return true
	}
	for {
		if stopRegistered() {
			return nil
		}
		if !bootLauncherAlive(b.launcher) {
			// The launcher may have started qemu and exited between the scan and the liveness check.
			stopRegistered()
			return nil
		}
		if time.Now().After(deadline) {
			if engine.Next.Runtime().Process == engine.DarwinNextProcess {
				return emuboot.NextLeaseBusy(b.index)
			}
			return bootKillTree(b.launcher)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(startingQemuPoll):
		}
	}
}

// A managed shutdown or window-close request cancels both the boot probe and setup. An ordinary
// process exit during waitBoot follows its existing adoption/relaunch rules.
func (m *Manager) watchBootProcess(ctx context.Context, i int, q host.Process, cancel context.CancelCauseFunc, setup bool) {
	if q.PID == 0 || q.Created == 0 {
		return
	}
	go func() {
		for {
			if m.bootStopped(i, q) {
				cancel(errBootStopped)
				return
			}
			// The classic window's close event is cheap to poll here. The new engine's window
			// program is checked by the boot wait (once a second) and after qemu exits, not
			// four times a second.
			if !m.managedWindow(i) {
				if emuwindow.BootWindowClosing(q) {
					cancel(errBootClosing)
					return
				}
			}
			if !q.Alive() {
				if setup {
					cancel(nil)
				}
				return
			}
			if !sleepOrDone(ctx, 250*time.Millisecond) {
				return
			}
		}
	}()
}

func differentBootProcess(old, now host.Process) bool { return emuboot.DifferentProcess(old, now) }

// qemuScan, when a test sets it, replaces the process scan behind List, Info, StopTargets and qemuOf (not findQemu), so
// a test sees exactly the qemu processes it wants. nil: the real scan of the Manager's root. The real scan does not
// take another root's mas_<i> for the test root's (adb.QemuBelongsTo: the runtime file in
// %LOCALAPPDATA%\Temp\avd\running, before it exists the run lock in the instance directory), but a test should not
// depend on what runs on the machine either.
var qemuScan func(indexes []int) map[int]host.Process

// Keep the scan hook local for Manager integration tests.
func scanQemuOf(roots []*root.Root, indexes []int) (map[int]host.Process, error) {
	return emuboot.Scan(roots, indexes, listQemuProcesses)
}

// listQemuProcesses is the host snapshot API; tests inject platform failures here.
var listQemuProcesses = func() ([]host.Process, error) {
	return host.ListProcessesMatching(emuboot.IsQemu)
}

// scanQemu finds the qemu processes of the given indexes of m's root with one process snapshot.
func (m *Manager) scanQemu(indexes []int) (map[int]host.Process, error) {
	if m.Root == nil {
		return map[int]host.Process{}, nil
	}
	return scanQemuOf([]*root.Root{m.Root}, indexes)
}

// findQemu is the qemu process of instance i of m's root (always a real process scan, see qemuScan).
func (m *Manager) findQemu(i int) (host.Process, bool, error) {
	procs, err := m.scanQemu([]int{i})
	if err != nil {
		return host.Process{}, false, err
	}
	p, ok := procs[i]
	return p, ok, nil
}

// qemus is the process scan of the queries: qemuScan when a test set it, else m.scanQemu.
func (m *Manager) qemus(indexes []int) (map[int]host.Process, error) {
	if qemuScan != nil {
		return qemuScan(indexes), nil
	}
	return m.scanQemu(indexes)
}

// qemuOf is the qemu process of instance i of m's root, through qemuScan.
func (m *Manager) qemuOf(i int) (host.Process, bool, error) {
	procs, err := m.qemus([]int{i})
	if err != nil {
		return host.Process{}, false, err
	}
	p, ok := procs[i]
	return p, ok, nil
}
