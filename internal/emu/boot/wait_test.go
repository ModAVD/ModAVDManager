package boot

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/host"
)

func TestRegistrationOnlyChangesProbeTiming(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		event, timeout, want time.Duration
	}{
		{"event", 1500 * time.Millisecond, time.Minute, 1500 * time.Millisecond},
		{"silent", 0, time.Minute, 5 * time.Second},
		{"short-budget", 0, 3 * time.Second, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				q := host.Process{PID: 42, Created: 100}
				track := make(chan struct{})
				if tc.event > 0 {
					time.AfterFunc(tc.event, func() { close(track) })
				}
				scans, probes, recoveries := 0, 0, 0
				proc := Processes{
					Find:    func() (host.Process, bool, error) { scans++; return q, true, nil },
					Stopped: func(host.Process) bool { return false },
					Closing: func(host.Process) bool { return false },
				}
				d := Device{Registration: track, Probe: func(context.Context, bool) (bool, bool) {
					probes++
					if probes == 2 && time.Since(start) != tc.want {
						t.Fatalf("second probe after %v, want %v", time.Since(start), tc.want)
					}
					// A single answer without boot completion must resume normal polling.
					return probes == 3, probes >= 2
				}, Recover: func(context.Context) (bool, error) { recoveries++; return false, nil }}
				r := Request{PackagedLauncher: true, Emulator: &q, Timeout: tc.timeout, Poll: time.Second, ReportPoll: 100 * time.Millisecond}
				got, err := Wait(t.Context(), r, proc, d, Reporting{}, nil, nil, nil)
				if err != nil || got.PID != q.PID || probes != 3 || time.Since(start) != tc.want+time.Second || recoveries != scans-2 {
					t.Fatalf("got %v, %v after %v, scans %d probes %d recoveries %d", got, err, time.Since(start), scans, probes, recoveries)
				}
			})
		})
	}
}

func TestStopWhileWaitingForRegistration(t *testing.T) {
	q := host.Process{PID: 42, Created: 100}
	probes := 0
	proc := Processes{
		Find:    func() (host.Process, bool, error) { return q, true, nil },
		Stopped: func(host.Process) bool { return false },
		Closing: func(host.Process) bool { return probes > 0 },
	}
	d := Device{Registration: make(chan struct{}), Probe: func(context.Context, bool) (bool, bool) { probes++; return false, false }}
	_, err := Wait(t.Context(), Request{PackagedLauncher: true, Emulator: &q, Timeout: time.Minute, Poll: time.Millisecond}, proc, d, Reporting{}, nil, nil, nil)
	if err != ErrClosing || probes != 1 {
		t.Fatalf("err=%v, probes=%d", err, probes)
	}
}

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
