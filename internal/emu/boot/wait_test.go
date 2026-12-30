package boot

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/errs"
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
				track := make(chan bool)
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
	d := Device{Registration: make(chan bool), Probe: func(context.Context, bool) (bool, bool) { probes++; return false, false }}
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

func TestWaitLostRegistration(t *testing.T) {
	if !bootRegistrationHint {
		t.Skip("registration notifications disabled")
	}
	for _, tc := range []struct {
		name                             string
		seen, answer, replace, recovered bool
		want                             int
	}{
		{"lost", true, false, false, false, 1},
		{"tracker failed", false, false, false, false, 0},
		{"guest already answered", true, true, false, false, 0},
		{"pid reused", true, false, true, false, 0},
		{"other recovery", true, false, false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				q := host.Process{PID: 42, Created: 77}
				track := make(chan bool, 1)
				track <- tc.seen
				started := time.Now()
				probes, attempts := 0, 0
				proc := Processes{
					Find: func() (host.Process, bool, error) {
						if tc.replace && probes == 2 {
							q.Created++
						}
						return q, true, nil
					},
					Stopped: func(host.Process) bool { return false },
					Closing: func(host.Process) bool { return false },
				}
				d := Device{
					Registration: track,
					Probe: func(context.Context, bool) (bool, bool) {
						probes++
						return probes == 5, probes == 5 || tc.answer && probes == 2
					},
					Recover: func(context.Context) (bool, error) { return tc.recovered && probes == 2, nil },
					Restore: func(ctx context.Context, p host.Process) (bool, bool) {
						attempts++
						if probes != 3 || p.Created != 77 || time.Since(started) != time.Second {
							t.Error("incorrect recovery timing or identity")
						}
						if until, ok := ctx.Deadline(); !ok || time.Until(until) > time.Second {
							t.Error("unbounded recovery")
						}
						return true, true
					},
				}
				req := Request{Emulator: &q, PackagedLauncher: true, Timeout: time.Minute, Poll: time.Second, ReportPoll: time.Second}
				_, err := Wait(t.Context(), req, proc, d, Reporting{}, nil, nil, nil)
				if err != nil || attempts != tc.want || probes != 5 {
					t.Fatalf("attempts=%d probes=%d err=%v", attempts, probes, err)
				}
			})
		})
	}
}

func TestWaitRegistrationRespectsDeadline(t *testing.T) {
	if !bootRegistrationHint {
		t.Skip("registration notifications disabled")
	}
	synctest.Test(t, func(t *testing.T) {
		q := host.Process{PID: 42, Created: 100}
		reg := make(chan bool, 1)
		reg <- true
		proc := Processes{
			Find:    func() (host.Process, bool, error) { return q, true, nil },
			Stopped: func(host.Process) bool { return false },
			Closing: func(host.Process) bool { return false },
		}
		d := Device{
			Registration: reg,
			Probe:        func(context.Context, bool) (bool, bool) { return false, false },
			Restore: func(context.Context, host.Process) (bool, bool) {
				t.Fatal("not enough time for recovery")
				return false, false
			},
		}
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		_, err := Wait(ctx, Request{Emulator: &q, PackagedLauncher: true, Timeout: time.Minute, Poll: time.Second, ReportPoll: time.Second}, proc, d, Reporting{}, nil, nil, nil)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

// A guest that cannot finish its boot ends the wait at once, but never one that answers.
func TestCrashedGuestEndsTheWait(t *testing.T) {
	crash := errors.New("guest kernel panic")
	for _, answers := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			q := host.Process{PID: 42, Created: 100}
			start, probes := time.Now(), 0
			proc := Processes{
				Find:    func() (host.Process, bool, error) { return q, true, nil },
				Stopped: func(host.Process) bool { return false },
				Closing: func(host.Process) bool { return false },
			}
			d := Device{Probe: func(context.Context, bool) (bool, bool) { probes++; return probes == 20, answers }}
			b := Reporting{Crashed: func() error {
				if time.Since(start) < 5*time.Second {
					return nil
				}
				return crash
			}}
			_, err := Wait(t.Context(), Request{PackagedLauncher: true, Emulator: &q, Timeout: time.Minute, Poll: time.Second, ReportPoll: 100 * time.Millisecond}, proc, d, b, nil, nil, nil)
			if answers && (err != nil || probes != 20) || !answers && (err != crash || time.Since(start) != 5*time.Second) {
				t.Fatalf("answers=%v: error %v after %v and %d probes", answers, err, time.Since(start), probes)
			}
		})
	}
}

// Android is up and adb never answers: the wait ends a while after that is known, not with the boot timeout. Whatever
// takes the evidence back (Android shuts down, adb is refused and Recover deals with it) starts that time anew.
func TestPackagedBootWithoutADBEndsEarly(t *testing.T) {
	const grace, timeout = 30 * time.Second, 5 * time.Minute
	at := func(d time.Duration) func(time.Duration) bool {
		return func(now time.Duration) bool { return now >= d }
	}
	unusable := errors.New("only adb does not connect")
	for _, tc := range []struct {
		name      string
		up        func(time.Duration) bool // nil: no evidence but adb
		adb       func(time.Duration) bool
		classic   bool
		want      time.Duration
		err       error
		registers int
	}{
		{"never answers", at(8 * time.Second), nil, false, 8*time.Second + grace, unusable, 3},
		{"answers in time", at(8 * time.Second), at(20 * time.Second), false, 20 * time.Second, nil, 1},
		{"Android never up", at(timeout * 2), nil, false, timeout, nil, 0},
		{"no evidence", nil, nil, false, timeout, nil, 0},
		{"taken back", func(now time.Duration) bool { return now >= 8*time.Second && now != 20*time.Second }, nil, false, 21*time.Second + grace, unusable, 4},
		{"the classic engine has its own report", at(0), nil, true, timeout, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				q := host.Process{PID: 42, Created: 100}
				start, registers := time.Now(), 0
				proc := Processes{
					Find:    func() (host.Process, bool, error) { return q, true, nil },
					Stopped: func(host.Process) bool { return false },
					Closing: func(host.Process) bool { return false },
				}
				d := Device{
					Probe: func(context.Context, bool) (bool, bool) {
						ok := tc.adb != nil && tc.adb(time.Since(start))
						return ok, ok
					},
					Recover:  func(context.Context) (bool, error) { return false, nil },
					Register: func(context.Context) bool { registers++; return false },
					Unusable: func(time.Time) error { return unusable },
				}
				b := Reporting{ClassicReported: func(host.Process) bool { return false }}
				if tc.up != nil {
					b.AndroidUp = func(p host.Process) bool {
						if p != q {
							t.Errorf("asked about %+v", p)
						}
						return tc.up(time.Since(start))
					}
				}
				r := Request{PackagedLauncher: !tc.classic, Emulator: &q, Timeout: timeout, Poll: time.Second, ReportPoll: time.Second,
					RegisterEvery: 10 * time.Second, AdbAfterBoot: grace}
				got, err := Wait(t.Context(), r, proc, d, b, nil, nil, nil)
				if took := time.Since(start); took != tc.want || registers != tc.registers {
					t.Errorf("took %v with %d registrations, want %v with %d", took, registers, tc.want, tc.registers)
				}
				switch {
				case tc.err != nil && !errors.Is(err, tc.err),
					tc.err == nil && tc.adb != nil && (err != nil || got != q),
					tc.err == nil && tc.adb == nil && errs.CodeOf(err) != errs.Timeout:
					t.Errorf("got %+v, %v", got, err)
				}
			})
		})
	}
}
