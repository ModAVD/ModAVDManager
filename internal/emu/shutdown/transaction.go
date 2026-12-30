package shutdown

import (
	"context"
	"time"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/diag"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
)

type StopRequest struct {
	Index                int
	Force                bool
	Expected             *host.Process
	Exact                bool
	StartWait, StartPoll time.Duration
	WindowWait           time.Duration
	LogsDir, Origin      string
	Policy               Policy
}

// StopEffects are scoped to the same instance. Admission and the stop/restart
// locks are provided by the caller; these effects do not claim another target.
type StopEffects struct {
	Find              func() (host.Process, bool, error)
	Starting, Booting func() bool
	Unregistered      func() error
	PublishReceipt    func(host.Process) bool
	RemoveReceipt     func()
	Ops               func(context.Context, host.Process, *diag.ShutdownTrace) Ops
	// SettleWindow is supplied only for an engine with a separate owned window.
	SettleWindow func(host.Process, time.Duration, func())
}

type Outcome struct {
	Method, AdbState string
	Process          host.Process
	Synced           bool
	Seconds          float64
	UnverifiedPID    uint32
	SystemCrashed    bool
}

// Execute selects the current target, applies the existing expected-process
// gate, then drives shutdown and the receipt/window cleanup under the caller's lock.
func Execute(ctx context.Context, log *logx.Logger, req StopRequest, fx StopEffects) (Outcome, error) {
	i := req.Index
	started := time.Now()
	var res Outcome
	p, ok, err := fx.Find()
	if err != nil {
		return Outcome{}, err
	}
	// launching: p appeared while we waited for a start, so Android cannot be up yet (see the header comment).
	launching := false
	if !ok && fx.Starting() {
		// A start of this instance is under way but has not launched qemu yet (prechecks, the private server ...).
		// already_offline would be a success the start then overrides by booting the instance. Wait a little for its
		// qemu, still holding the stop lock: a start that has not got past its stop-lock check yet then cannot launch
		// before this stop is over, and no other stop can get in between (see the header comment).
		log.Infof("ModAVD 实例 %d 正在开机，等模拟器起来再关（最多 %.0f 秒）", i, req.StartWait.Seconds())
		var found, starting bool
		p, found, starting, err = WaitStartingQemu(ctx, req.StartWait, req.StartPoll,
			fx.Find, fx.Starting)
		if err != nil {
			return Outcome{}, err
		}
		if !found && starting {
			return Outcome{}, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正在开机，模拟器还没起来，稍后再关", i).
				WithAdvice("开机前的检查（硬件加速、Vulkan 等）可能要一两分钟"), map[string]string{errs.Reason: "starting"})
		}
		ok = found
		// Only a qemu that really is that start's fresh one goes without a sync. One that was there all along (the
		// first scan can come back empty when the process snapshot fails) may be a booted guest: it takes the normal
		// path, sync included, even if that runs past the budget.
		launching = found && JustLaunched(p.StartedAt(), started, fx.Booting())
		if found && !launching {
			log.Warnf("ModAVD 实例 %d 等开机时找到的模拟器不是刚拉起的（pid %d），按正常关机处理", i, p.PID)
		}
	}
	if !ok {
		if err := fx.Unregistered(); err != nil {
			return Outcome{}, err
		}
		res.Method = "already_offline"
		if fx.SettleWindow != nil {
			// Trace only if a verified leftover window is actually processed.
			// There was no live QEMU to send ADB or shutdown commands to.
			var trace *diag.ShutdownTrace
			fx.SettleWindow(host.Process{}, req.WindowWait, func() {
				trace = diag.NewShutdownTrace(started, req.Origin)
				trace.Mark("stop", "qemu-already-offline")
				trace.Mark("window", "start")
			})
			if trace != nil {
				trace.Mark("window", "done")
				trace.Finish(res.Method, nil)
				trace.Save(req.LogsDir, i)
			}
		}
		return res, nil
	}
	// Only the boot the caller launched: a user's restart of the same instance is not ours to end.
	if req.Expected != nil && (emuboot.DifferentProcess(*req.Expected, p) ||
		req.Exact && (req.Expected.PID == 0 || req.Expected.Created == 0 || p.PID == 0 || p.Created == 0)) {
		res.Method = "kept"
		if req.Exact && p.PID != 0 && p.PID == req.Expected.PID &&
			(p.Created == 0 || req.Expected.Created == 0) {
			res.UnverifiedPID = p.PID
		}
		return res, nil
	}
	// The qemu this stop handles: restart waits for this very process (PID and creation time) to be gone.
	res.Process = p
	// Publish after admission and before guest shutdown work. The boot can now stop its own work, even if
	// QEMU exits and the stop releases its lock between two boot polls.
	recorded := fx.PublishReceipt(p)
	var trace *diag.ShutdownTrace
	if fx.SettleWindow != nil {
		trace = diag.NewShutdownTrace(started, req.Origin)
		trace.Mark("stop", "start")
		defer trace.Save(req.LogsDir, i)
	}
	ops := fx.Ops(ctx, p, trace)
	ops.Trace = trace
	ops.OnCrash = func() { res.SystemCrashed = true }
	if prepare := ops.Prepare; prepare != nil {
		ops.Prepare = func() (string, string) {
			state, problem := prepare()
			res.AdbState = state
			return state, problem
		}
	}
	var method string
	var synced bool
	if ops.VerifiedStop != nil {
		method, synced, err = ops.VerifiedStop(req.Force, started.Add(Budget))
	} else if launching {
		method, synced, err = RunLaunching(ctx, log, i, LaunchingKillTimeout(time.Since(started)), ops)
	} else {
		method, synced, err = req.Policy.Run(ctx, log, i, req.Force, started, ops)
	}
	res.Method, res.Synced = method, synced
	if err == nil && fx.SettleWindow != nil {
		// The engine is gone. The window program follows it within seconds; one that does not is ended by its
		// recorded PID (never looked up by name). What is left of the stop budget bounds the wait.
		wait := req.WindowWait
		if left := Budget - time.Since(started); left < wait {
			wait = max(left, time.Second)
		}
		trace.Mark("window", "start")
		fx.SettleWindow(p, wait, nil)
		trace.Mark("window", "done")
	}
	trace.Finish(method, err)
	res.Seconds = time.Since(started).Seconds()
	if err != nil {
		if recorded && p.Alive() {
			fx.RemoveReceipt()
		}
		return Outcome{}, err
	}
	return res, nil
}
