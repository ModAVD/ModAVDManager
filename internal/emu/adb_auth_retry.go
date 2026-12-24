package emu

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/errs"
	"modavd/internal/host"
)

// errADBAuthExpired marks the boot wait's timeout after the private adb server
// was restarted once and Android kept answering unauthorized, or when another
// online instance ruled that restart out. It is the cause of the errors of
// adbUnauthorizedError and adbUnauthorizedOtherInstanceError, not a Code of its own.
var errADBAuthExpired = errors.New("adb authorization expired")

// errADBAuthExpiredAfterRetry marks the final error after the one automatic
// shutdown and boot. It is distinct so finalizing that error again is harmless.
var errADBAuthExpiredAfterRetry = errors.New("adb authorization expired after automatic restart")

const adbAuthRetryWarning = "实例 %d：adb 授权可能已过期，正在关机并重新开机一次"

// adbAuthRetryBudget belongs to one top-level Start, not to a caller's ctx.
// The synchronous Start nested in the cold restart shares it through ctx; two
// independent calls with the same parent ctx each get a fresh budget.
type adbAuthRetryBudget struct {
	used atomic.Bool
}

type adbAuthRetryBudgetKey struct{}

func withADBAuthRetryBudget(ctx context.Context) context.Context {
	if adbAuthRetryBudgetFrom(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, adbAuthRetryBudgetKey{}, &adbAuthRetryBudget{})
}

func adbAuthRetryBudgetFrom(ctx context.Context) *adbAuthRetryBudget {
	budget, _ := ctx.Value(adbAuthRetryBudgetKey{}).(*adbAuthRetryBudget)
	return budget
}

func (b *adbAuthRetryBudget) tryUse() bool {
	return b != nil && b.used.CompareAndSwap(false, true)
}

func adbAuthRetryWasUsed(ctx context.Context) bool {
	budget := adbAuthRetryBudgetFrom(ctx)
	return budget != nil && budget.used.Load()
}

// adbAuthRetryCandidate is handed out of start, whose deferred locks have not
// been released yet, to startBooted. Only startBooted may call coldRestart:
// Stop and its nested Start need the start lock that start still holds here.
type adbAuthRetryCandidate struct {
	err     error
	process host.Process
}

func (c *adbAuthRetryCandidate) Error() string { return c.err.Error() }
func (c *adbAuthRetryCandidate) Unwrap() error { return c.err }

// newADBAuthRetryCandidate checks only facts observed by this launch. An already
// running instance has res.Launched == false; an unfinished boot wait has
// attempt.Waited == false. Neither a different error nor a canceled ctx qualifies.
// The process is the qemu the wait observed (res.qemu): a wait that ends with an
// error leaves attempt.Process empty.
func newADBAuthRetryCandidate(ctx context.Context, err error, res *StartResult, attempt emuboot.Attempt) *adbAuthRetryCandidate {
	if !errors.Is(err, errADBAuthExpired) || ctx.Err() != nil ||
		res == nil || !res.Launched || !attempt.Waited ||
		res.qemu.PID == 0 || res.qemu.Created == 0 {
		return nil
	}
	budget := adbAuthRetryBudgetFrom(ctx)
	if budget == nil || budget.used.Load() {
		return nil
	}
	return &adbAuthRetryCandidate{err: err, process: res.qemu}
}

// tryADBAuthRetry consumes the budget before the shutdown starts. A failed or
// canceled shutdown never makes it available again. The restart closure calls
// coldRestart with the process identity observed in this launch, never a fresh lookup.
func tryADBAuthRetry(ctx context.Context, candidate *adbAuthRetryCandidate, onRetry func(), restart func() (*StartResult, error)) (bool, *StartResult, error) {
	budget := adbAuthRetryBudgetFrom(ctx)
	if candidate == nil || budget == nil || restart == nil || ctx.Err() != nil || !budget.tryUse() {
		return false, nil, nil
	}
	if ctx.Err() != nil {
		return true, nil, ctx.Err()
	}
	if onRetry != nil {
		onRetry()
	}
	res, err := restart()
	return true, res, err
}

// retryADBAuthAfterBoot runs from startBooted after start has released its locks.
// The one progress message is followed by the nested boot's progress mapped onto
// the remaining part of the same bar, so callers still see strictly rising Done.
func (m *Manager) retryADBAuthAfterBoot(ctx context.Context, i int, opt StartOptions, candidate *adbAuthRetryCandidate) (bool, *StartResult, error) {
	opt, announce := withADBAuthRetryProgress(opt, i)
	warning := fmt.Sprintf(adbAuthRetryWarning, i)
	handled, retried, err := tryADBAuthRetry(ctx, candidate, func() {
		m.Log.Warnf(adbAuthRetryWarning, i)
		if announce != nil {
			announce()
		}
	}, func() (*StartResult, error) {
		opt.adbAuthRestart = true
		return m.coldRestart(ctx, i, opt, &candidate.process)
	})
	if handled && retried != nil {
		retried.Warnings = append([]string{warning}, retried.Warnings...)
	}
	return handled, retried, err
}

// adbAuthRestartOptions are the options of the boot that repeats opt's: the refused one never got to its setup, so
// nothing it was asked for (the execution bridge, headless, a trial ramdisk) may be left out. The app and the game
// session are the outer Start's, which goes on with this boot.
func adbAuthRestartOptions(opt StartOptions) StartOptions {
	opt.adbAuthRestart = false
	opt.Launch, opt.Game, opt.WaitGame = nil, false, false
	opt.bridgeLocked = opt.bridgeLocked || opt.nextBridgeAction != ""
	opt.bootTraceReason, opt.stopTraceOrigin = "adb-auth-restart", ""
	return opt
}

// withADBAuthRetryProgress emits the retry's progress once, then maps the
// nested boot's 0..1000 scale onto the rest of this Start's bar. Values that
// do not advance are dropped: the task-level callback may itself be a consumer
// of the outer bar, and the public progress contract is strictly increasing.
func withADBAuthRetryProgress(opt StartOptions, i int) (StartOptions, func()) {
	forward := opt.Progress
	if forward == nil {
		return opt, nil
	}
	last := progressBooted
	onRetry := func() {
		forward(Progress{Step: "adb_auth_restart", Message: fmt.Sprintf(adbAuthRetryWarning, i), Done: progressBooted, Total: progressTotal})
	}
	opt.Progress = func(ev Progress) {
		done := min(max(ev.Done, 0), progressTotal)
		ev.Done = progressBooted + (progressTotal-progressBooted)*done/progressTotal
		if ev.Done <= last {
			return
		}
		last = ev.Done
		ev.Total = progressTotal
		forward(ev)
	}
	return opt, onRetry
}

// adbAuthErrorAfterRetry replaces the ordinary authorization error only when this
// top-level Start already spent its retry budget. With no retry it leaves the
// first error (and its shutdown-and-boot-again advice) untouched.
func adbAuthErrorAfterRetry(ctx context.Context, i int, err error, logsDir string) error {
	if !errors.Is(err, errADBAuthExpired) || !adbAuthRetryWasUsed(ctx) {
		return err
	}
	msg := fmt.Sprintf("ModAVD 实例 %d 已自动关机并重新开机一次，但安卓仍然拒绝 adb（unauthorized）。请手动正常关机并再开一次；若仍然失败，再检查环境变量是否让模拟器和 adb 使用了不同的 adbkey，以及是否有别的程序重启了私有 adb server", i)
	return errs.Wrap(errs.Timeout, errADBAuthExpiredAfterRetry, msg+"。日志见 "+logsDir)
}
