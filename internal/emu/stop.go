package emu

import (
	"context"
	"fmt"
	"os"
	"time"

	"modavd/internal/emu/shutdown"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
)

// stopBudget is the worst case of every stop path, counted from the first look for qemu (see the shutdown constants
// in manager.go; the caller in AUTO-MAS gives close 30 s in all).
const stopBudget = shutdown.Budget

// guestShutdownCommand asks Android to shut down through its framework (see the header comment).
const guestShutdownCommand = "svc power shutdown"

// guestShutdownProbe is the look at the guest after a shutdown command that came back with 0 (gracefulShutdown): the
// two properties Android's shutdown sets, labeled (adb trims the output, so position says nothing about an empty one),
// and a last line that says the shell ran to the end. sys.shutdown.requested is set by the ShutdownThread as it begins
// (before the shutdown broadcast), sys.powerctl at its low-level shutdown, which hands over to init; both are cleared
// by the next boot. Readable as shell, no su.
const guestShutdownProbe = shutdown.ProbeCommand

const shutdownProbeEnd = shutdown.ProbeEnd

// shutdownProbeTimeout bounds guestShutdownProbe (it is answered in tens of ms by a guest that runs normally); it
// counts against the graceful window, which stays within gracefulDeadline.
const shutdownProbeTimeout = shutdown.ProbeTimeout

// guestHomeCommand presses HOME unless nothing or the home screen is in front (the top resumed activity is the home
// activity's package), and says which: "app" when it pressed it, "home" when not.
const guestHomeCommand = `home=$(cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME | tail -n 1); ` +
	`top=$(dumpsys activity activities | grep -m 1 topResumedActivity); ` +
	`case "$top" in ""|*=null*|*" ${home%%/*}/"*) echo home ;; *) input keyevent KEYCODE_HOME && echo app ;; esac`

// An extra "dldisk" line indicates a download disk to release before sync (both engines have one now).
const guestHomeScript = downloadDiskProbe + guestHomeCommand

// startingQemuWait / startingQemuPoll: how long and how often a stop looks for the qemu of a start that holds the
// start lock but has not launched it yet. homeWait: how long an app sent home gets before the sync (see the header
// comment). Variables for tests.
var (
	startingQemuWait = 10 * time.Second
	startingQemuPoll = 500 * time.Millisecond
	homeWait         = shutdown.DefaultPolicy().HomeWait
	// shutdownResends is how many times gracefulShutdown sends the shutdown command again when the guest took no
	// notice of it, shutdownResendGap how long it waits before each (ModAVD/ModAVD#320). Both inside the graceful
	// window, so no limit moves.
	shutdownResends   = shutdown.DefaultPolicy().Resends
	shutdownResendGap = shutdown.DefaultPolicy().ResendGap
	// shutdownResendMinLeft is the least that must be left of the window for a resend to go out after the pause.
	shutdownResendMinLeft = shutdown.DefaultPolicy().ResendMinLeft
)

// stopOpsOf builds the side effects of a stop on qemu p (Manager.stopOpsFor); a variable so a test can drive Stop
// without an emulator.
var stopOpsOf = (*Manager).stopOpsFor

// CancelStartForStop interrupts the manager's start with the same cause as
// a stop seen by the boot watcher. The boot must not add setup advice that
// assumes the emulator will keep running.
func CancelStartForStop(cancel context.CancelCauseFunc) {
	cancel(errBootStopped)
}

func bridgeRestartBusy(i int) error {
	return errs.WithDetail(errs.Newf(errs.Busy, "ModAVD 实例 %d 正在为执行桥重新开机，稍后再关", i), errs.Reason, "starting")
}

// CheckBridgeRestart lets the manager reject a stop before creating a job,
// even while the bridge itself holds the stop lock. Progress is best effort.
// Stop must still acquire the restart lock before calling BeforeShutdown.
func (m *Manager) CheckBridgeRestart(i int) error {
	if state, ok := m.readBridgeBoot(i); ok && state.Restarting && m.lockHeld(i, bridgeBootLock) {
		return bridgeRestartBusy(i)
	}
	return nil
}

// Stop shuts instance i down (see StopResult.Method). Stopping an offline instance is not an error, but stopping one
// whose start has not launched qemu yet is errs.Busy (see shutdown.WaitStartingQemu). errs.Internal when Windows refuses to
// end qemu (see qemuNotEnded). An external stop of a creating instance is errs.Busy unless CancelCreate is explicit;
// Force only selects the shutdown method. While the execution bridge's startup task restarts the instance (from its
// first restart until the task ends, emubridge.go) a stop that is not the task's own is errs.Busy, Force or not;
// before that the instance is stopped as usual, and the task then gives up its restart.
func (m *Manager) Stop(ctx context.Context, i int, opt StopOptions) (*StopResult, error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	if opt.Force && !forceStopSupported(in.Engine.Runtime()) {
		return nil, errs.New(errs.Unsupported, "macOS Next 只允许核验身份并同步数据后正常关机")
	}
	if in.Engine.Runtime().Process == engine.DarwinNextProcess {
		snapshot, err := m.Root.SnapshotRuntime()
		if err != nil {
			return nil, err
		}
		m = m.withRuntime(snapshot)
	}
	m.TypingDone(i)
	m.touch.Close(i)
	m.RecoverOverlay(i) // a boot screen that is gone must not leave the windows disabled (overlay.go)
	c := &logx.Collector{}
	mm := m.withLog(c.Sink())
	l, err := mm.lock(ctx, i, "stop", stopLockWait, "正由另一次关闭在关")
	if err != nil {
		return nil, err
	}
	defer l.Unlock()

	// Check after taking the stop lock: a creation may have begun while we waited for another stop.
	state, _, _ := mm.creationAttempt().State(i)
	creating := state == creationCreating && !opt.creating
	if creating && !opt.CancelCreate {
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正在新建（后台开机做初始化），不能关机", i).
			WithAdvice(fmt.Sprintf("等新建做完；进度用 modavd status 查看；确实要打断请用 modavd stop %d --cancel-create", i)), map[string]string{errs.Reason: "locked", errs.Lock: "create"})
	}
	if creating {
		if err := mm.creationAttempt().RequestCancelLocked(i); err != nil {
			return nil, errs.Wrap(errs.Internal, err, "请求取消新建失败")
		}
	}
	task, _ := ctx.Value(bridgeBootContextKey{}).(*bridgeBoot)
	if !creating && (task == nil || task.i != i) {
		// The bridge's startup task relaunches qemu after its own shutdown. Hold its restart lock through the whole stop,
		// so a task that has not restarted yet does not (bridgeBoot.restart). Do not wait: a task that holds it is
		// restarting and needs the stop lock for its next shutdown.
		bridgeLock, ok, err := mm.tryOperationLock(i, bridgeBootLock)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, bridgeRestartBusy(i)
		}
		defer bridgeLock.Unlock()
	}
	if opt.BeforeShutdown != nil {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		opt.BeforeShutdown()
	}

	started := time.Now()
	fx := shutdown.StopEffects{
		Find:           func() (host.Process, bool, error) { return mm.qemuOf(i) },
		Starting:       func() bool { return mm.lockHeld(i, "start") },
		Booting:        func() bool { return mm.booting(i) },
		Unregistered:   func() error { return mm.unregisteredLauncher(i) },
		PublishReceipt: func(p host.Process) bool { return mm.recordStoppedQemu(i, p) },
		RemoveReceipt:  func() { _ = os.Remove(mm.stoppedQemuPath(i)) },
		Ops: func(ctx context.Context, p host.Process, trace *shutdownTrace) shutdown.Ops {
			if trace != nil {
				ctx = context.WithValue(ctx, shutdownTraceKey{}, trace)
			}
			return stopOpsOf(mm, ctx, i, p)
		},
	}
	if in.Engine.Runtime().Window == engine.WindowManager {
		fx.SettleWindow = func(p host.Process, wait time.Duration, verified func()) {
			mm.settleWindowProgram(i, p, wait, verified)
		}
	}
	policy := shutdownPolicy()
	policy.EndRefused = creating || opt.creating
	result, err := shutdown.Execute(ctx, mm.Log, shutdown.StopRequest{
		Index: i, Force: opt.Force, Expected: opt.expect, Exact: opt.exactExpect,
		StartWait: startingQemuWait, StartPoll: startingQemuPoll, WindowWait: windowProgramExitWait,
		LogsDir: mm.Root.LogsDir(), Origin: shutdownOrigin(opt, creating), Policy: policy,
	}, fx)
	if err != nil {
		return nil, err
	}
	if result.Method != "kept" && !opt.restarting && !opt.creating && !creating && (task == nil || task.i != i) {
		mm.cleanupIdleAdb(ctx, time.Until(started.Add(stopBudget)))
	}
	return &StopResult{
		Index: i, Name: in.Name, InterruptedCreate: creating, Method: result.Method,
		Synced: result.Synced, Seconds: result.Seconds, Warnings: c.Messages(),
		PID: int(result.Process.PID), Process: result.Process, AdbState: result.AdbState,
		unverifiedQemuPID: result.UnverifiedPID,
	}, nil
}
