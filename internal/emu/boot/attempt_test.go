package boot

import (
	"context"
	"slices"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
)

// TestRelaunchAfterAdoptedGone: the start boots the instance itself only for an adopted qemu that went away soon after
// the adopt (the window's ×) without a stop of the instance, in its first round, and never for the boot watch.
func TestRelaunchAfterAdoptedGone(t *testing.T) {
	gone := errs.Wrap(errs.LaunchFailed, ErrAdoptedGone, "gone")
	other := errs.New(errs.LaunchFailed, "emulator.exe exited")
	const exitWindow = 30 * time.Second
	soon, late := 2*time.Second, exitWindow+time.Second
	for _, c := range []struct {
		name       string
		round      int
		watch      bool
		err        error
		adoptedFor time.Duration
		stopSeen   bool
		want       bool
	}{
		{"× shortly after the adopt", 1, false, gone, soon, false, true},
		{"right at the limit", 1, false, gone, exitWindow, false, true},
		{"adopted for longer", 1, false, gone, late, false, false},
		{"a stop was seen", 1, false, gone, soon, true, false},
		{"second round", 2, false, gone, soon, false, false},
		{"boot watch", 1, true, gone, soon, false, false},
		{"another error", 1, false, other, soon, false, false},
		{"timeout", 1, false, errs.New(errs.Timeout, "timeout"), soon, false, false},
	} {
		if got := mayRelaunch(c.round, c.watch, c.err, c.adoptedFor, exitWindow, c.stopSeen); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
func TestWaitPinnedOnlyTracksIdentifiedProcessesAndReleasesRound(t *testing.T) {
	original := host.Process{PID: 20, Created: 1}
	reused := host.Process{PID: original.PID, Created: 2}
	var revisions []uint64
	var waitCtx context.Context
	result, err := WaitPinned(t.Context(), WaitEffects{
		Observe: func(_ host.Process, _ bool) error { return nil },
		Watch: func(ctx context.Context, p host.Process, cancel context.CancelCauseFunc) {
			revisions = append(revisions, p.Created)
			waitCtx = ctx
		},
		Wait: func(_ context.Context, see func(host.Process), _ *bool) (host.Process, error) {
			see(host.Process{PID: original.PID})
			see(original)
			see(original)
			see(reused)
			return reused, nil
		},
		AfterBoot: func(ctx context.Context, p host.Process) error { return nil },
		Closing:   func(host.Process) bool { return true },
		Stopped:   func() bool { return true },
		Release: func() {
			if waitCtx.Err() == nil {
				t.Fatal("wait watchers must be canceled before releasing the lock")
			}
		},
	})
	if err != ErrStopped || result.Process.Created != 2 || !slices.Equal(revisions, []uint64{1, 2}) {
		t.Fatalf("result %+v, error %v, watched %v", result, err, revisions)
	}
}

func TestWaitPinnedObservationFailureReleasesBeforeDeviceProbe(t *testing.T) {
	q := host.Process{PID: 41, Created: 1}
	failure := errs.New(errs.LaunchFailed, "window")
	released := 0
	_, err := WaitPinned(t.Context(), WaitEffects{
		Observe: func(got host.Process, changed bool) error {
			if !changed || DifferentProcess(got, q) {
				t.Fatal("unexpected identity", got)
			}
			return failure
		},
		Watch: func(context.Context, host.Process, context.CancelCauseFunc) { t.Fatal("started watcher") },
		Wait: func(ctx context.Context, see func(host.Process), stop *bool) (host.Process, error) {
			return Wait(ctx, Request{Timeout: 300 * time.Second}, Processes{
				Find:    func() (host.Process, bool, error) { return q, true, nil },
				Stopped: func(host.Process) bool { return false },
				Closing: func(host.Process) bool { return false },
			}, Device{Probe: func(context.Context, bool) (bool, bool) {
				t.Fatal("probed guest after presentation failed")
				return false, false
			}}, Reporting{}, see, stop, nil)
		},
		AfterBoot: func(context.Context, host.Process) error { t.Fatal("ran setup"); return nil },
		Closing:   func(host.Process) bool { return false },
		Stopped:   func() bool { return false },
		Release:   func() { released++ },
	})
	if err != failure || released != 1 {
		t.Fatalf("err=%v released=%d", err, released)
	}
}
