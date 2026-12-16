//go:build windows

package emu

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/instsettings"
)

// reclaimHooks replaces what reclaim does to a guest for one test.
type reclaimHooks struct {
	running  bool
	windowed bool
	calls    []string
	starts   []StartOptions
	// what the steps return
	startErr, trimErr, stopErr, compactErr error
	wait                                   trimWaitResult
	uptime                                 float64
	marked                                 bool
}

func (h *reclaimHooks) install(t *testing.T) {
	t.Helper()
	find, start, stop, trim, wait, compact, windowed, uptime := reclaimFindQemu, reclaimStart, reclaimStop,
		reclaimTrim, reclaimWaitTrim, reclaimCompact, reclaimWindowed, reclaimUptime
	t.Cleanup(func() {
		reclaimFindQemu, reclaimStart, reclaimStop, reclaimTrim, reclaimWaitTrim, reclaimCompact,
			reclaimWindowed, reclaimUptime = find, start, stop, trim, wait, compact, windowed, uptime
	})
	reclaimFindQemu = func(*Manager, int) (host.Process, bool, error) {
		h.calls = append(h.calls, "find")
		if h.running {
			return host.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe"}, true, nil
		}
		return host.Process{}, false, nil
	}
	reclaimWindowed = func(*Manager, int, host.Process) (bool, bool) {
		h.calls = append(h.calls, "windowed")
		return h.windowed, true
	}
	reclaimStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		h.calls = append(h.calls, "start")
		h.starts = append(h.starts, opt)
		return &StartResult{}, h.startErr
	}
	reclaimStop = func(_ *Manager, ctx context.Context, _ int) ([]string, error) {
		h.calls = append(h.calls, "stop")
		if ctx.Err() != nil {
			h.calls = append(h.calls, "stop-canceled")
		}
		return nil, h.stopErr
	}
	reclaimTrim = func(_ *Manager, _ context.Context, i int) (*DiskTrimResult, error) {
		h.calls = append(h.calls, "trim")
		if h.trimErr != nil {
			return nil, h.trimErr
		}
		return &DiskTrimResult{Index: i, DiscardMaxBytes: 4096}, nil
	}
	reclaimWaitTrim = func(_ *Manager, _ context.Context, _ int, marker float64) trimWaitResult {
		h.calls = append(h.calls, fmt.Sprintf("wait %.1f", marker))
		return h.wait
	}
	reclaimCompact = func(_ *Manager, _ context.Context, i int) (*DiskCompactResult, error) {
		h.calls = append(h.calls, "compact")
		if h.compactErr != nil {
			return nil, h.compactErr
		}
		return &DiskCompactResult{Index: i, FreedBytes: 1 << 30}, nil
	}
	reclaimUptime = func(*Manager, context.Context, int) (float64, bool) {
		h.calls = append(h.calls, "uptime")
		return h.uptime, h.marked
	}
}

func (h *reclaimHooks) trace() string { return strings.Join(h.calls, " ") }

// An instance that is off is booted headless, trimmed and waited for, shut down
// and compacted, and stays off.
func TestDiskReclaimStoppedInstance(t *testing.T) {
	h := &reclaimHooks{marked: true, uptime: 12.5, wait: trimWaitResult{Confirmed: true}}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stopped || res.WasRunning || res.Restarted || !res.TrimConfirmed || res.TrimTimedOut ||
		res.TrimMessage != "" || res.DiscardMaxBytes != 4096 || res.Compact == nil || res.Compact.FreedBytes != 1<<30 {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find start uptime trim wait 12.5 stop compact" {
		t.Fatalf("steps: %s", got)
	}
	if len(h.starts) != 1 || !h.starts[0].Headless || h.starts[0].Window || !h.starts[0].noAutoTrim {
		t.Fatalf("start options %+v", h.starts)
	}
}

// A running instance is refused without Yes, and with it is trimmed, shut down,
// compacted and started again the way it ran (window or headless).
func TestDiskReclaimRunningNeedsYes(t *testing.T) {
	for _, windowed := range []bool{true, false} {
		h := &reclaimHooks{running: true, windowed: windowed, marked: true, uptime: 7, wait: trimWaitResult{Confirmed: true}}
		h.install(t)
		m := New(managerTestRoot(t, 3), nil)
		if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); errs.CodeOf(err) != errs.Busy ||
			!strings.Contains(err.Error(), "--yes") {
			t.Fatalf("windowed %v without yes: %v", windowed, err)
		}
		if got := h.trace(); got != "find" {
			t.Fatalf("windowed %v asked nothing more: %s", windowed, got)
		}
		h.calls = nil
		res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
		if err != nil {
			t.Fatalf("windowed %v: %v", windowed, err)
		}
		if !res.WasRunning || !res.Restarted || res.Stopped {
			t.Fatalf("windowed %v result %+v", windowed, res)
		}
		if got := h.trace(); got != "find windowed uptime trim wait 7.0 stop compact start" {
			t.Fatalf("windowed %v steps: %s", windowed, got)
		}
		if len(h.starts) != 1 || h.starts[0].Window != windowed || h.starts[0].Headless != !windowed {
			t.Fatalf("windowed %v start options %+v", windowed, h.starts)
		}
	}
}

// An engine without the disk tools is refused before anything boots.
func TestDiskReclaimUnsupportedEngineDoesNotBoot(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	markInstanceEngine(t, m, 3, engine.Kind("bogus"))
	h := &reclaimHooks{marked: true}
	h.install(t)
	if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("err = %v", err)
	}
	if got := h.trace(); got != "" {
		t.Fatalf("touched something: %s", got)
	}
}

// A wait that hits its limit is reported, and the compaction still runs.
func TestDiskReclaimTrimTimeoutStillCompacts(t *testing.T) {
	h := &reclaimHooks{marked: true, wait: trimWaitResult{TimedOut: true}}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.TrimConfirmed || !res.TrimTimedOut || res.Compact == nil || !res.Stopped {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find start uptime trim wait 0.0 stop compact" {
		t.Fatalf("steps: %s", got)
	}
}

// Without a guest uptime there is no marker, so nothing is waited for.
func TestDiskReclaimNoUptimeDoesNotWait(t *testing.T) {
	h := &reclaimHooks{marked: false}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.TrimConfirmed || res.TrimMessage == "" || !res.Stopped {
		t.Fatalf("result %+v", res)
	}
	if got := h.trace(); got != "find start uptime trim stop compact" {
		t.Fatalf("steps: %s", got)
	}
}

// A failed step ends the run there; an instance that was off is shut down again.
func TestDiskReclaimFailureStopsStoppedInstance(t *testing.T) {
	cases := []struct {
		name string
		set  func(*reclaimHooks)
		want string
	}{
		{"start", func(h *reclaimHooks) { h.startErr = errs.New(errs.LaunchFailed, "起不来") },
			"find start stop"},
		{"trim", func(h *reclaimHooks) { h.trimErr = errs.New(errs.Internal, "trim 失败") },
			"find start uptime trim stop"},
		{"stop", func(h *reclaimHooks) { h.stopErr = errs.New(errs.Internal, "关不掉") },
			"find start uptime trim wait 0.0 stop stop"},
		{"compact", func(h *reclaimHooks) { h.compactErr = errs.New(errs.Internal, "整理失败") },
			"find start uptime trim wait 0.0 stop compact"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &reclaimHooks{marked: true}
			c.set(h)
			h.install(t)
			m := New(managerTestRoot(t, 3), nil)
			if _, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{}); err == nil {
				t.Fatal("no error")
			}
			if got := h.trace(); got != c.want {
				t.Fatalf("steps: %s, want %s", got, c.want)
			}
		})
	}
}

// The running instance is not started again after a failed compaction.
func TestDiskReclaimRunningNotRestartedOnFailure(t *testing.T) {
	h := &reclaimHooks{running: true, marked: true, compactErr: errs.New(errs.Internal, "整理失败")}
	h.install(t)
	m := New(managerTestRoot(t, 3), nil)
	res, err := m.DiskReclaim(t.Context(), 3, DiskReclaimOptions{Yes: true})
	if errs.CodeOf(err) != errs.Internal || res.Restarted {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if got := h.trace(); got != "find windowed uptime trim wait 0.0 stop compact" {
		t.Fatalf("steps: %s", got)
	}
}

// A boot marked as a reclaim boot leaves the automatic trim to reclaim, which does its own.
func TestAfterBootNextNoAutoTrim(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fakeNextQemu(t)
	fastDebloatWait(t)
	f := &nextBootFake{discard: 4096}
	m.ADB.Exec = f.exec
	run := func(ctx context.Context) {
		t.Helper()
		if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}
	run(t.Context()) // the first setup: its fresh disk is not trimmed
	if n := f.count("sm idle-maint run"); n != 0 {
		t.Fatalf("the first setup trimmed %d times", n)
	}
	run(withoutAutoTrim(t.Context()))
	if n := f.count("sm idle-maint run"); n != 0 {
		t.Fatalf("a reclaim boot trimmed %d times itself", n)
	}
	run(t.Context())
	if n := f.count("sm idle-maint run"); n != 1 {
		t.Fatalf("a normal later boot trimmed %d times, want 1", n)
	}
}

// ---- the vold wait -------------------------------------------------------------------

// voldLog is one line in logcat's -v monotonic format.
func voldLog(at float64, pid, tid int, msg string) string {
	return fmt.Sprintf("%10.3f %4d %4d I vold    : %s", at, pid, tid, msg)
}

func TestTrimLogStateOf(t *testing.T) {
	parse := func(lines ...string) []voldLine { return parseVoldTrimLog(strings.Join(lines, "\n")) }
	cases := []struct {
		name   string
		lines  []voldLine
		marker float64
		want   trimLogState
		msg    string
	}{
		{"trimmed", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trimmed 4096 bytes on /data in 1000ms")), 10, trimLogDone, ""},
		{"zero bytes", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trimmed 0 bytes on /data in 0ms")), 10, trimLogDone, ""},
		{"failed", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trim failed on /data: Input/output error")), 10, trimLogFailed, "Trim failed on /data: Input/output error"},
		{"before the marker", parse(voldLog(5, 1, 2, "Starting trim of /data"),
			voldLog(6, 1, 2, "Trimmed 4096 bytes on /data in 1000ms")), 10, trimLogPending, ""},
		{"another mount", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "Trimmed 4096 bytes on /cache in 1000ms")), 10, trimLogPending, ""},
		{"another thread", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 3, 4, "Trimmed 4096 bytes on /data in 1000ms")), 10, trimLogPending, ""},
		{"overlapping rounds, the last", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(12, 3, 4, "Starting trim of /data"), voldLog(13, 3, 4, "Trimmed 4096 bytes on /data in 500ms")), 10, trimLogDone, ""},
		{"maintenance ended without a result", parse(voldLog(10, 1, 2, "Starting trim of /data"),
			voldLog(11, 1, 2, "idle maintenance completed")), 10, trimLogFailed, "vold 的空闲维护结束了，但没有 /data 的回收结果"},
		{"maintenance ended before any start", parse(voldLog(10, 1, 2, "idle maintenance completed")), 10, trimLogPending, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, msg := trimLogStateOf(c.lines, c.marker)
			if got != c.want || msg != c.msg {
				t.Fatalf("= %v %q, want %v %q", got, msg, c.want, c.msg)
			}
		})
	}
}

// guestAnswers answers the guest commands of the wait through the reclaimGuest hook.
type guestAnswers struct {
	cmds []string
	// answer gets the command and its number (1 for the first) and returns adb's result.
	answer func(cmd string, n int) adb.Result
}

func (g *guestAnswers) install(t *testing.T) {
	t.Helper()
	guest := reclaimGuest
	t.Cleanup(func() { reclaimGuest = guest })
	reclaimGuest = func(_ *Manager, _ context.Context, _ int, command string) adb.Result {
		g.cmds = append(g.cmds, command)
		return g.answer(command, len(g.cmds))
	}
}

func countPrefix(cmds []string, prefix string) int {
	n := 0
	for _, c := range cmds {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func fastReclaimWait(t *testing.T) {
	t.Helper()
	limit, every := reclaimWaitLimit, reclaimWaitEvery
	reclaimWaitLimit, reclaimWaitEvery = 50*time.Millisecond, time.Millisecond
	t.Cleanup(func() { reclaimWaitLimit, reclaimWaitEvery = limit, every })
}

func TestGuestUptime(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(cmd string, n int) adb.Result {
		if cmd != "cat /proc/uptime" {
			t.Fatalf("command %q", cmd)
		}
		if n == 1 {
			return adb.Result{Code: 0, Out: "123.5 400.0\n"}
		}
		return adb.Result{Code: 0, Out: "not a number\n"}
	}}
	g.install(t)
	if up, ok := m.guestUptime(t.Context(), 3); !ok || up != 123.5 {
		t.Fatalf("uptime = %v %v", up, ok)
	}
	if _, ok := m.guestUptime(t.Context(), 3); ok {
		t.Fatal("read a bad uptime")
	}
}

func TestWaitTrimDone(t *testing.T) {
	fastReclaimWait(t)
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(cmd string, n int) adb.Result {
		if !strings.HasPrefix(cmd, `logcat -d -t 1000 -v monotonic -b main,system -s "vold:*"`) {
			t.Fatalf("command %q", cmd)
		}
		if n == 1 {
			return adb.Result{Code: 0, Out: voldLog(10, 1, 2, "Starting trim of /data") + "\n"}
		}
		return adb.Result{Code: 0, Out: voldLog(10, 1, 2, "Starting trim of /data") + "\n" +
			voldLog(11, 1, 2, "Trimmed 4096 bytes on /data in 900ms") + "\n"}
	}}
	g.install(t)
	if got := m.waitTrimDone(t.Context(), 3, 9); !got.Confirmed || got.TimedOut || got.Message != "" {
		t.Fatalf("wait = %+v after %v", got, g.cmds)
	}
	if n := countPrefix(g.cmds, "logcat"); n != 2 {
		t.Fatalf("logcat polls = %d, want 2", n)
	}
}

func TestWaitTrimDoneTimeout(t *testing.T) {
	fastReclaimWait(t)
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(string, int) adb.Result { return adb.Result{Code: 0, Out: "nothing\n"} }}
	g.install(t)
	got := m.waitTrimDone(t.Context(), 3, 9)
	if !got.TimedOut || got.Confirmed || got.Message != "" {
		t.Fatalf("wait = %+v", got)
	}
}

func TestWaitTrimDoneCanceled(t *testing.T) {
	fastReclaimWait(t)
	reclaimWaitEvery = 10 * time.Millisecond
	m := New(managerTestRoot(t, 3), nil)
	g := &guestAnswers{answer: func(string, int) adb.Result { return adb.Result{Code: 0, Out: "nothing\n"} }}
	g.install(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
	defer cancel()
	if got := m.waitTrimDone(ctx, 3, 9); got.Confirmed || got.TimedOut {
		t.Fatalf("wait = %+v", got)
	}
}
