package shutdown

import (
	"context"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
)

// WaitStartingQemu polls find every poll, for up to wait, while starting() says a start holds the start lock.
// found: its qemu appeared. stillStarting: no qemu, and the start lock is still held at the end; false when the start
// let go without one (it failed, or was canceled before launching), so the instance is simply offline. A cancel ends
// the wait with errs.Canceled.
func WaitStartingQemu(ctx context.Context, wait, poll time.Duration, find func() (host.Process, bool, error),
	starting func() bool) (p host.Process, found, stillStarting bool, err error) {
	deadline := time.Now().Add(wait)
	for {
		if p, ok, err := find(); err != nil {
			return host.Process{}, false, false, err
		} else if ok {
			return p, true, false, nil
		}
		if !starting() {
			// A start that launched qemu and then failed leaves it running (a cancel never ends qemu): look once
			// more, it may have appeared between the two checks.
			p, ok, err := find()
			return p, ok, false, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return host.Process{}, false, true, nil
		}
		select {
		case <-ctx.Done():
			return host.Process{}, false, true, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		case <-time.After(min(poll, left)):
		}
	}
}

// JustLaunched: a qemu found while waiting for a start that began waiting at waitStarted, is that start's freshly
// launched one. The start holds the boot lock from just before the launch until sys.boot_completed (booting), and a
// qemu launched during the wait was created after it began (2 s of slack for the clocks of the snapshot).
func JustLaunched(processStarted, waitStarted time.Time, booting bool) bool {
	if booting {
		return true
	}
	return !processStarted.IsZero() && !processStarted.Before(waitStarted.Add(-2*time.Second))
}
