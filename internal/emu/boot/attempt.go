package boot

import (
	"context"
	"errors"
	"time"

	"modavd/internal/host"
)

// Attempt reports what one round observed. It carries no operation that can
// act on another instance. A preparation error has Waited=false.
type Attempt struct {
	Process                  host.Process
	Adopted                  *host.Process
	AdoptedAt                time.Time
	Waited, Pinned, StopSeen bool
}

// StartRounds only repeats the short-lived ordinary adoption failure covered
// by mayRelaunch. The caller prepares each round under its existing start lock.
func StartRounds(reason string, exitWindow time.Duration, run func(string) (Attempt, error), onRetry func(host.Process)) (Attempt, error) {
	for round := 1; ; round++ {
		result, err := run(reason)
		if !result.Waited || result.Adopted == nil ||
			!mayRelaunch(round, result.Pinned, err, time.Since(result.AdoptedAt), exitWindow, result.StopSeen) {
			return result, err
		}
		onRetry(*result.Adopted)
		reason = "adopted-process-exited"
	}
}

// WaitEffects binds the watcher and probes to that round only. Release is the
// existing boot lock release (a no-op for an adopted boot).
type WaitEffects struct {
	Observe   func(host.Process, bool) error
	Watch     func(context.Context, host.Process, context.CancelCauseFunc)
	Wait      func(context.Context, func(host.Process), *bool) (host.Process, error)
	AfterBoot func(context.Context, host.Process) error
	Closing   func(host.Process) bool
	Stopped   func() bool
	Release   func()
}

func WaitPinned(ctx context.Context, fx WaitEffects) (Attempt, error) {
	waitCtx, cancel := context.WithCancelCause(ctx)
	var observed host.Process
	var observeErr error
	out := Attempt{Waited: true}
	observe := func(q host.Process) {
		changed := q.PID != 0 && q.Created != 0 && (observed.PID == 0 || DifferentProcess(observed, q))
		if observeErr != nil {
			return
		}
		if changed {
			observed = q
		}
		if observeErr = fx.Observe(q, changed); observeErr != nil {
			// Abort just this wait. Release the boot lock on the same path
			// as a stop, even when no watcher was started.
			cancel(observeErr)
			return
		}
		if changed {
			fx.Watch(waitCtx, q, cancel)
		}
	}
	found, err := fx.Wait(waitCtx, observe, &out.StopSeen)
	out.Process = found
	if observeErr != nil {
		err = observeErr
	} else if err == nil {
		err = fx.AfterBoot(waitCtx, found)
	}
	closing := err == ErrClosing || context.Cause(waitCtx) == ErrClosing || fx.Closing(observed)
	stopped := err == ErrStopped || context.Cause(waitCtx) == ErrStopped || fx.Stopped()
	cancel(nil)
	fx.Release()
	if stopped {
		return out, ErrStopped
	}
	if closing {
		return out, ErrClosing
	}
	return out, err
}

// mayRelaunch: the start boots the instance itself after the qemu it adopted exited before Android was
// up (err is ErrAdoptedGone). That is a guest which was powering off and no longer answered adb when the start looked
// (the window's ×, measured 11-02: adb goes about 1.3 s after the click, qemu 5–8 s), so only in the first round,
// never for the boot watch, only when the exit came within shutdownExitWait of the adopt, and only when no stop of
// this instance was seen meanwhile. A qemu adopted for longer, or ended by a stop (modavd stop, AUTO-MAS stopping a
// start it gave up on), was turned off on purpose: booting it again would overrule that.
func mayRelaunch(round int, watch bool, err error, adoptedFor, exitWindow time.Duration, stopSeen bool) bool {
	return round == 1 && !watch && errors.Is(err, ErrAdoptedGone) && adoptedFor <= exitWindow && !stopSeen
}
