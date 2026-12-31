package boot

import (
	"context"
	"fmt"
	"modavd/internal/host"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func writeReportBytes(t *testing.T, path, s string, appendTo bool) {
	t.Helper()
	mode := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if appendTo {
		mode = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	}
	f, err := os.OpenFile(path, mode, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(s)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("write=%v close=%v", err, closeErr)
	}
}

func TestPackagedBootReportAppendBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.log")
	writeReportBytes(t, path, "WARNING | Boot completed in 7000 ms\n", false)
	r := NewPackagedBootReport(path)
	if r == nil || r.Reported() {
		t.Fatal("previous boot's complete marker counted")
	}
	writeReportBytes(t, path, "INFO | Boot completed in 8000 ms\nWARNING | quoted Boot completed in 8000 ms\nWARNING | Boot completed in 8 ms suffix\nWARNING | Boot completed in -1 ms\nWARNING | Boot completed in 9223372036854775808 ms\nWARNING | Boot completed in 8x ms\n09:01:02.123456 42 WARNING unrelated.cc:25 | Boot completed in 8000 ms\n", true)
	if r.Reported() {
		t.Fatal("malformed marker counted")
	}
	writeReportBytes(t, path, "WARNING | Boot completed in 9000 ms", true)
	if r.Reported() {
		t.Fatal("unterminated marker counted")
	}
	// The launcher on Windows ends its lines with CR CR LF.
	writeReportBytes(t, path, "\r\r", true)
	if r.Reported() {
		t.Fatal("CR without newline counted")
	}
	writeReportBytes(t, path, "\n", true)
	if !r.Reported() {
		t.Fatal("valid current complete marker not observed")
	}
	// A report stays usable while the original log is appended normally.
	writeReportBytes(t, path, "INFO | next log line\n", true)
	if !r.Reported() {
		t.Fatal("ordinary append invalidated marker")
	}
	// If the retained file later shrinks, do not keep the marker.
	writeReportBytes(t, path, "WARNING | Boot completed in 9 ms\n", false)
	if r.Reported() {
		t.Fatal("truncation retained marker")
	}
}

func TestPackagedBootReportPartialBeforeLaunch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.log")
	writeReportBytes(t, path, "WARNING | Boot completed in 7", false)
	r := NewPackagedBootReport(path)
	writeReportBytes(t, path, "000 ms\n", true)
	if r.Reported() {
		t.Fatal("old incomplete line became current report")
	}
	writeReportBytes(t, path, "11:22:33.456789 123 WARNING guest_status.cc:25 | Boot completed in 8000 ms\n", true)
	if !r.Reported() {
		t.Fatal("stock verbose marker not read")
	}
}

func TestPackagedBootReportAbsentAndReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "launch.log")
	r := NewPackagedBootReport(path)
	if r == nil || r.Reported() {
		t.Fatal("report before file exists")
	}
	writeReportBytes(t, path, "INFO | start\n", false)
	if r.Reported() {
		t.Fatal("non-report accepted")
	}
	if err := os.Rename(path, filepath.Join(dir, "old.log")); err != nil {
		t.Fatal(err)
	}
	writeReportBytes(t, path, "WARNING | Boot completed in 7000 ms\n", false)
	if r.Reported() {
		t.Fatal("replacement counted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeReportBytes(t, path, "WARNING | Boot completed in 7000 ms\n", false)
	if r.Reported() {
		t.Fatal("invalidated path reactivated")
	}
}

func TestPackagedBootReportTruncateRegrow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.log")
	writeReportBytes(t, path, strings.Repeat("stale previous boot line\n", 20), false)
	r := NewPackagedBootReport(path)
	writeReportBytes(t, path, strings.Repeat("rewritten different bytes\n", 30)+"WARNING | Boot completed in 7000 ms\n", false)
	if r.Reported() {
		t.Fatal("same file truncated and regrown with different anchor")
	}
}

func TestPackagedBootReportBoundedChunksAndMissingAfterMatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.log")
	r := NewPackagedBootReport(path)
	writeReportBytes(t, path, strings.Repeat("X", packagedReportRead+100)+"WARNING | Boot completed in 7000 ms\n", false)
	if r.Reported() || r.offset != packagedReportRead {
		t.Fatal("first read not bounded or embedded marker accepted")
	}
	if r.Reported() {
		t.Fatal("embedded marker accepted after long line")
	}
	writeReportBytes(t, path, "WARNING | Boot completed in 0 ms\n", true)
	if !r.Reported() {
		t.Fatal("valid report after long line missed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if r.Reported() {
		t.Fatal("deleted log retained positive report")
	}
}

func TestPackagedReportRecoveryBoundaries(t *testing.T) {
	if !bootRegistrationHint {
		t.Skip("Windows registration path only")
	}
	// The launcher's real process stays alive when a synthetic qemu briefly
	// disappears from the lookup. A made-up PID is not alive on Windows.
	launcher, ok := host.ProcessIdentity(uint32(os.Getpid()))
	if !ok || launcher.Created == 0 {
		t.Fatal("test launcher identity unavailable")
	}
	for _, tc := range []struct {
		name                                                                                                              string
		marker, tracker, answer, replace, absent, stop, close, cancel, otherRecovery, invalidAt, deadline, preflightUntil time.Duration
		present, adopted, classic, unknownIdentity, noReadyFromRestore, uncertainSend                                     bool
		wantAttempts, wantRegister                                                                                        int
		wantFirst, timeReady                                                                                              time.Duration
		wantFailure                                                                                                       bool
	}{
		{name: "one_missing", marker: 7 * time.Second, wantAttempts: 1, wantRegister: 1, wantFirst: 9 * time.Second, timeReady: 9 * time.Second},
		{name: "no_marker", timeReady: 30 * time.Second},
		{name: "online_or_unresponsive_transport", marker: 7 * time.Second, present: true, wantAttempts: 1, wantFirst: 9 * time.Second, timeReady: 30 * time.Second},
		{name: "tracker_already_tried", marker: 7 * time.Second, tracker: 2 * time.Second, present: true, wantAttempts: 1, wantFirst: 3 * time.Second, timeReady: 28 * time.Second},
		{name: "tracker_preflight_before_marker", marker: 7 * time.Second, tracker: 2 * time.Second, preflightUntil: 5 * time.Second, wantAttempts: 1, wantFirst: 3 * time.Second, timeReady: 28 * time.Second},
		{name: "marker_preflight_then_tracker", marker: 7 * time.Second, tracker: 11250 * time.Millisecond, preflightUntil: 12 * time.Second, wantAttempts: 2, wantRegister: 1, wantFirst: 9 * time.Second, timeReady: 12250 * time.Millisecond},
		{name: "marker_uncertain_send_then_tracker", marker: 7 * time.Second, tracker: 11250 * time.Millisecond, uncertainSend: true, wantAttempts: 1, wantRegister: 1, wantFirst: 9 * time.Second, timeReady: 28250 * time.Millisecond},
		{name: "tracker_and_report_due_together", marker: 7 * time.Second, tracker: 8 * time.Second, wantAttempts: 1, wantRegister: 1, wantFirst: 9 * time.Second, timeReady: 9 * time.Second},
		{name: "first_answer_before_report", marker: 7 * time.Second, answer: 5 * time.Second, timeReady: 28 * time.Second},
		{name: "same_pid_new_creation", marker: 7 * time.Second, replace: 8 * time.Second, timeReady: 30 * time.Second},
		{name: "process_disappeared", marker: 7 * time.Second, absent: 8 * time.Second, timeReady: 30 * time.Second},
		{name: "authorization_recovery", marker: 7 * time.Second, otherRecovery: 8 * time.Second, timeReady: 28 * time.Second},
		{name: "adopted", marker: 7 * time.Second, adopted: true, timeReady: 28 * time.Second},
		{name: "classic", marker: 7 * time.Second, classic: true, timeReady: 28 * time.Second},
		{name: "unknown_identity", marker: 7 * time.Second, unknownIdentity: true, timeReady: 30 * time.Second},
		{name: "invalidated_marker", marker: 7 * time.Second, invalidAt: 8 * time.Second, timeReady: 30 * time.Second},
		{name: "not_enough_budget", marker: 7 * time.Second, deadline: 9500 * time.Millisecond, wantFailure: true},
		{name: "stopped", marker: 7 * time.Second, stop: 8 * time.Second, wantFailure: true},
		{name: "closed", marker: 7 * time.Second, close: 8 * time.Second, wantFailure: true},
		{name: "canceled", marker: 7 * time.Second, cancel: 8 * time.Second, wantFailure: true},
		{name: "registration_without_ready", marker: 7 * time.Second, noReadyFromRestore: true, wantAttempts: 1, wantRegister: 1, wantFirst: 9 * time.Second, timeReady: 28 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				now := func() time.Duration { return time.Since(start) }
				q := host.Process{PID: 42, Created: 77}
				if tc.unknownIdentity {
					q.Created = 0
				}
				reg := make(chan bool, 1)
				if tc.tracker > 0 {
					time.AfterFunc(tc.tracker, func() { reg <- true })
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancel > 0 {
					time.AfterFunc(tc.cancel, cancel)
				}
				req := Request{Emulator: &launcher, PackagedLauncher: !tc.classic, Timeout: time.Minute, Poll: time.Second, ReportPoll: time.Second}
				if tc.deadline > 0 {
					req.Timeout = tc.deadline
				}
				if tc.adopted {
					req.Emulator = nil
					req.Adopted = &q
				}
				elapsedReached := func(at time.Duration) bool { return at > 0 && now() >= at }
				proc := Processes{Find: func() (host.Process, bool, error) {
					p := q
					if elapsedReached(tc.replace) {
						p.Created++
					}
					return p, !(tc.absent > 0 && now() == tc.absent), nil
				}, Stopped: func(host.Process) bool { return elapsedReached(tc.stop) },
					Closing: func(host.Process) bool { return elapsedReached(tc.close) }, StopHeld: func() bool { return false }}
				attempts, registrations := 0, 0
				first := time.Duration(0)
				recoveredOther := false
				d := Device{Registration: reg, Probe: func(context.Context, bool) (bool, bool) {
					ready := registrations > 0 && !tc.noReadyFromRestore && !tc.uncertainSend || now() >= 28*time.Second
					return ready, ready || tc.answer > 0 && now() == tc.answer
				}, Recover: func(context.Context) (bool, error) {
					if !recoveredOther && tc.otherRecovery > 0 && now() == tc.otherRecovery {
						recoveredOther = true
						return true, nil
					}
					return false, nil
				},
					Restore: func(ctx context.Context, p host.Process) (bool, bool) {
						attempts++
						if first == 0 {
							first = now()
						}
						if p != q {
							t.Error("different boot identity")
						}
						until, ok := ctx.Deadline()
						if !ok || time.Until(until) > time.Second {
							t.Error("unbounded restore")
						}
						if tc.present || now() < tc.preflightUntil {
							return false, false
						}
						registrations++
						return true, !tc.uncertainSend
					}}
				if tc.adopted || tc.classic {
					d.Registration = nil
				}
				b := Reporting{ClassicReported: func(host.Process) bool { return false }, PackagedReported: func() bool {
					return elapsedReached(tc.marker) && !elapsedReached(tc.invalidAt)
				}}
				got, err := Wait(ctx, req, proc, d, b, nil, nil, nil)
				if (err != nil) != tc.wantFailure || attempts != tc.wantAttempts || registrations != tc.wantRegister || first != tc.wantFirst {
					t.Fatalf("got %s, err %v attempts %d sent %d first=%v elapsed=%v", fmt.Sprint(got), err, attempts, registrations, first, now())
				}
				if !tc.wantFailure && (got.PID != q.PID || now() != tc.timeReady) {
					t.Fatalf("ready path after %v, want %v; result=%+v", now(), tc.timeReady, got)
				}
			})
		})
	}
}

func TestPackagedReportIgnoredOnNonWindows(t *testing.T) {
	if bootRegistrationHint {
		t.Skip("non-Windows registration path only")
	}
	synctest.Test(t, func(t *testing.T) {
		q := host.Process{PID: 42, Created: 77}
		probes := 0
		proc := Processes{Find: func() (host.Process, bool, error) { return q, true, nil }, Stopped: func(host.Process) bool { return false }, Closing: func(host.Process) bool { return false }}
		device := Device{Probe: func(context.Context, bool) (bool, bool) { probes++; return probes == 2, probes == 2 },
			Restore: func(context.Context, host.Process) (bool, bool) {
				t.Fatal("attempted to register on non-Windows")
				return false, false
			}}
		report := Reporting{PackagedReported: func() bool { t.Fatal("read packaged report on non-Windows"); return false }}
		got, err := Wait(t.Context(), Request{Emulator: &q, PackagedLauncher: true, Timeout: 10 * time.Second, Poll: time.Second, ReportPoll: time.Second}, proc, device, report, nil, nil, nil)
		if err != nil || got.PID != q.PID || probes != 2 {
			t.Fatalf("normal polling changed: %+v %v %d", got, err, probes)
		}
	})
}

// Real current Wait implementation; only the device/OS inputs are fixtures.
// No process, socket or ADB operations.
func TestIssue983EngineCompleteWithoutRegistrationHint(t *testing.T) {
	if !bootRegistrationHint {
		t.Skip("Windows registration path only")
	}
	path := filepath.Join(t.TempDir(), "mas_1-20261228-180000.log")
	if err := os.WriteFile(path, []byte("WARNING | earlier launch still retained\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cursor := NewPackagedBootReport(path)
	if cursor == nil {
		t.Fatal("could not capture log boundary")
	}
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		q := host.Process{PID: 42, Created: 77}
		track := make(chan bool) // existing tracker has no positive authorizing/device event
		restored, attempts := false, 0
		var firstRestore time.Duration
		// The official engine report appears before ADB can respond.
		time.AfterFunc(7*time.Second, func() {
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
			if err != nil {
				t.Error(err)
				return
			}
			_, err = f.WriteString("WARNING | Boot completed in 7000 ms\n")
			if closeErr := f.Close(); err != nil || closeErr != nil {
				t.Errorf("report write %v / %v", err, closeErr)
			}
		})
		proc := Processes{Find: func() (host.Process, bool, error) { return q, true, nil },
			Stopped: func(host.Process) bool { return false }, Closing: func(host.Process) bool { return false }}
		d := Device{Registration: track, Probe: func(context.Context, bool) (bool, bool) {
			ready := restored || time.Since(started) >= 28*time.Second
			return ready, ready
		}, Recover: func(context.Context) (bool, error) { return false, nil },
			Restore: func(ctx context.Context, p host.Process) (bool, bool) {
				attempts++
				firstRestore = time.Since(started)
				restored = true
				if p != q {
					t.Error("wrong qemu")
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Error("unbounded callback")
				}
				return true, true
			}}
		got, err := Wait(t.Context(), Request{Emulator: &q, PackagedLauncher: true, Timeout: time.Minute, Poll: time.Second, ReportPoll: time.Second, LogPath: path},
			proc, d, Reporting{PackagedReported: cursor.Reported}, nil, nil, nil)
		bytes, readErr := os.ReadFile(path)
		if readErr != nil || len(bytes) == 0 {
			t.Fatal(readErr)
		}
		if err != nil || got.PID != q.PID || attempts != 1 || firstRestore < 9*time.Second || firstRestore > 10*time.Second || time.Since(started) != firstRestore {
			t.Fatalf("real Wait missed confirmed current boot report: ready=%t err=%v attempts=%d firstRestore=%v elapsed=%v rawLog=%q", got.PID == q.PID, err, attempts, firstRestore, time.Since(started), bytes)
		}
	})
}
