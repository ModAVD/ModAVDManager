package boot

import (
	"context"
	"errors"
	"testing"
	"time"

	"modavd/internal/host"
)

func TestAdoptedBootDoesNotProbeReplacement(t *testing.T) {
	old := host.Process{PID: 42, Created: 100}
	replacement := host.Process{PID: 42, Created: 200}
	seen := false
	proc := Processes{
		Find:     func() (host.Process, bool, error) { return replacement, true, nil },
		StopHeld: func() bool { return true },
	}
	d := Device{Probe: func(context.Context, bool) (bool, bool) { t.Fatal("probed a different boot"); return false, false }}
	_, err := Wait(t.Context(), Request{Adopted: &old, Timeout: time.Second}, proc, d, Reporting{}, func(host.Process) { t.Fatal("observed another boot") }, &seen, nil)
	if !errors.Is(err, ErrAdoptedGone) || !seen {
		t.Fatalf("error=%v stop seen=%v", err, seen)
	}
}

func TestStopDuringProbeWinsOverReady(t *testing.T) {
	q := host.Process{PID: 42, Created: 100}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	proc := Processes{
		Find:    func() (host.Process, bool, error) { return q, true, nil },
		Stopped: func(host.Process) bool { return false },
		Closing: func(host.Process) bool { return false },
	}
	d := Device{Probe: func(_ context.Context, reregister bool) (bool, bool) {
		if reregister {
			t.Error("a newly launched boot tried to reregister")
		}
		cancel(ErrStopped)
		return true, true
	}}
	got, err := Wait(ctx, Request{Emulator: &q, Timeout: time.Second}, proc, d, Reporting{}, nil, nil, nil)
	if err != ErrStopped || got.PID != 0 {
		t.Fatalf("ready before stop: %+v %v", got, err)
	}
}

func TestReportedSleepWakesOnce(t *testing.T) {
	n := 0
	if !SleepUntilReported(t.Context(), time.Second, time.Millisecond, func() bool { n++; return n == 2 }) || n != 2 {
		t.Fatalf("reports=%d", n)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if SleepUntilReported(ctx, time.Second, time.Millisecond, func() bool { return false }) {
		t.Fatal("wait ignored cancellation")
	}
}
