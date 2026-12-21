package shutdown

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/logx"
)

// gracefulFake records what policy.Graceful does.
type gracefulFake struct {
	svc      adb.Result
	svcTakes time.Duration // how long the shutdown command runs (slept)
	probe    adb.Result
	alive    []bool // successive answers of alive; the last one repeats
	exitsAt  string // "wait": qemu exits during waitExit (alive is false from then on)
	calls    []string
	probeFor time.Duration
	waitFor  time.Duration
	// svcSeq / probeSeq: the answers of the successive shutdown commands / probes (the last one repeats); empty: svc /
	// probe above for all of them.
	svcSeq, probeSeq []adb.Result
	exitsAfterSends  int             // > 0: qemu exits during the first waitExit after this many shutdown commands
	sends            int             // shutdown commands sent
	svcTimeouts      []time.Duration // the limit each of them got
	waits            []time.Duration // every waitExit
	sleepShortWaits  bool            // a waitExit of up to a second really takes its time (the pause between commands)
	burnFirstWait    time.Duration   // the first waitExit (the pause) takes this long, whatever it was asked for
}

// nextAnswer takes the first answer of seq, leaving the last one in place.
func nextAnswer(seq []adb.Result, def adb.Result) (adb.Result, []adb.Result) {
	if len(seq) == 0 {
		return def, seq
	}
	if len(seq) == 1 {
		return seq[0], seq
	}
	return seq[0], seq[1:]
}

func (f *gracefulFake) steps() Guest {
	gone := false
	return Guest{
		Shutdown: func(timeout time.Duration) adb.Result {
			f.calls = append(f.calls, "shutdown")
			f.sends++
			f.svcTimeouts = append(f.svcTimeouts, timeout)
			time.Sleep(f.svcTakes)
			var r adb.Result
			r, f.svcSeq = nextAnswer(f.svcSeq, f.svc)
			return r
		},
		Probe: func(timeout time.Duration) adb.Result {
			f.calls = append(f.calls, "probe")
			f.probeFor = timeout
			var r adb.Result
			r, f.probeSeq = nextAnswer(f.probeSeq, f.probe)
			return r
		},
		Alive: func() bool {
			if gone {
				return false
			}
			a := f.alive[0]
			if len(f.alive) > 1 {
				f.alive = f.alive[1:]
			}
			return a
		},
		WaitExit: func(d time.Duration) {
			f.calls = append(f.calls, "wait")
			f.waitFor = d
			f.waits = append(f.waits, d)
			if len(f.waits) == 1 && f.burnFirstWait > 0 {
				time.Sleep(f.burnFirstWait)
			}
			if f.sleepShortWaits && d <= time.Second {
				time.Sleep(d)
			}
			if f.exitsAt == "wait" || (f.exitsAfterSends > 0 && f.sends >= f.exitsAfterSends) {
				gone = true
			}
		},
	}
}

func probeOut(req, ctl string) adb.Result {
	return adb.Result{Out: "req=" + req + "\nctl=" + ctl + "\n" + ProbeEnd}
}

// ModAVD/ModAVD#291: svc power shutdown came back with 0 while Android was already in its low-level shutdown, and the
// stop fell back to sync_kill at once. A 0 is now followed by the probe: a shutdown under way (a property set, or the
// guest no longer answering normally) waits for qemu as any other code does; only a guest that answers normally without
// either property has not begun, and that falls back at once.
func TestGracefulShutdownAfterExitZero(t *testing.T) {
	const window = 20 * time.Second
	policy := DefaultPolicy()
	policy.Resends = 0 // the resend has its own test below
	cases := []struct {
		name     string
		f        gracefulFake
		calls    string
		why      string // "" = shut down; a prefix otherwise
		logsSign string // the info line names this
	}{
		{"svc 0, qemu then exits by itself (powerctl)",
			gracefulFake{probe: probeOut("", "shutdown,userrequested"), alive: []bool{true}, exitsAt: "wait"},
			"shutdown,probe,wait", "", "sys.powerctl=shutdown,userrequested"},
		{"svc 0, shutdown requested",
			gracefulFake{probe: probeOut("0userrequested", ""), alive: []bool{true}, exitsAt: "wait"},
			"shutdown,probe,wait", "", "sys.shutdown.requested=0userrequested"},
		{"svc 0, adbd already gone",
			gracefulFake{probe: adb.Result{Code: 255, Out: "error: closed"}, alive: []bool{true}, exitsAt: "wait"},
			"shutdown,probe,wait", "", "返回码 255"},
		{"svc 0, device offline",
			gracefulFake{probe: adb.Result{Code: 1, Out: "error: device offline"}, alive: []bool{true}, exitsAt: "wait"},
			"shutdown,probe,wait", "", "device offline"},
		{"svc 0, probe cut short",
			gracefulFake{probe: adb.Result{Out: "req="}, alive: []bool{true}, exitsAt: "wait"},
			"shutdown,probe,wait", "", "没有跑完"},
		{"svc 0, shutting down but qemu never exits",
			gracefulFake{probe: probeOut("", "shutdown,userrequested"), alive: []bool{true}},
			"shutdown,probe,wait", "20 秒内没有自己退出", "sys.powerctl"},
		{"svc 0, guest answers and is not shutting down",
			gracefulFake{svc: adb.Result{Out: "usage: svc power ..."}, probe: probeOut("", ""), alive: []bool{true}},
			"shutdown,probe", "关机命令自己返回了，客体照常应答、没有关机的迹象，安卓没有开始关机: usage: svc power ...；查关机状态: " +
				"req= ctl= " + ProbeEnd, ""},
		{"svc 0, not shutting down, but qemu exited meanwhile",
			gracefulFake{probe: probeOut("", ""), alive: []bool{true, false}},
			"shutdown,probe,wait", "", ""},
		{"svc 0 after qemu exited",
			gracefulFake{alive: []bool{false}},
			"shutdown,wait", "", ""},
		{"svc 255 (adbd gone), qemu exits",
			gracefulFake{svc: adb.Result{Code: 255}, probe: adb.Result{Code: 255, Out: "error: closed"}, alive: []bool{true}, exitsAt: "wait"},
			"shutdown,probe,wait", "", ""},
		{"svc failed early, qemu never exits",
			gracefulFake{svc: adb.Result{Code: 1, Out: "error: device offline"}, probe: adb.Result{Code: 1, Out: "error: device offline"}, alive: []bool{true}},
			"shutdown,probe,wait", "20 秒内没有自己退出；关机命令返回码 1: error: device offline", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var lines []string
			f := c.f
			why := policy.Graceful(logx.New(func(_ logx.Level, msg string) { lines = append(lines, msg) }), 3, window,
				f.steps())
			if got := strings.Join(f.calls, ","); got != c.calls {
				t.Errorf("calls %s, want %s", got, c.calls)
			}
			if (c.why == "") != (why == "") || !strings.HasPrefix(why, c.why) {
				t.Errorf("why = %q, want %q", why, c.why)
			}
			if slices.Contains(f.calls, "probe") && f.probeFor != ProbeTimeout {
				t.Errorf("probe within %v, want %v", f.probeFor, ProbeTimeout)
			}
			if slices.Contains(f.calls, "wait") && (f.waitFor > window || f.waitFor < window-time.Second) {
				t.Errorf("waited %v, want what is left of %v", f.waitFor, window)
			}
			info := strings.Join(lines, "\n")
			if c.logsSign != "" && !strings.Contains(info, c.logsSign) {
				t.Errorf("logs %q do not name %q", info, c.logsSign)
			}
		})
	}
}

// ModAVD/ModAVD#320: the shutdown command that was sent while the guardian restarted zygote after the guest's own
// reboot is killed at once and the guest takes no notice of it; waiting for the whole window ended in sync + kill.
// Whatever code the command came back with, a guest that answers the probe normally without a shutdown property gets
// it again after the pause, at most shutdownResends times, all inside the window; one that is shutting down (a
// property set, or adbd gone) is never sent it again.
func TestGracefulShutdownResend(t *testing.T) {
	const window = 5 * time.Second // the pause between commands is 100 ms here, slept for real
	const gap = 100 * time.Millisecond
	normal := probeOut("", "")
	adbdGone := adb.Result{Code: 255, Out: "error: closed"}
	killed := adb.Result{Code: 137}
	cases := []struct {
		name    string
		f       gracefulFake
		resends int
		window  time.Duration
		calls   string
		sends   int
		why     string // "" = shut down; a prefix otherwise
	}{
		{name: "killed once, second command takes",
			f:       gracefulFake{svcSeq: []adb.Result{killed, {Code: 255}}, probeSeq: []adb.Result{normal, adbdGone}, alive: []bool{true}, exitsAfterSends: 2},
			resends: 2, window: window, calls: "shutdown,probe,wait,shutdown,probe,wait", sends: 2},
		{name: "killed twice, third command takes",
			f: gracefulFake{svcSeq: []adb.Result{killed, killed, {Code: 255}}, probeSeq: []adb.Result{normal, normal, adbdGone},
				alive: []bool{true}, exitsAfterSends: 3},
			resends: 2, window: window, calls: "shutdown,probe,wait,shutdown,probe,wait,shutdown,probe,wait", sends: 3},
		{name: "returns 0 without effect, second command takes",
			f:       gracefulFake{svcSeq: []adb.Result{{}, {Code: 255}}, probeSeq: []adb.Result{normal, adbdGone}, alive: []bool{true}, exitsAfterSends: 2},
			resends: 2, window: window, calls: "shutdown,probe,wait,shutdown,probe,wait", sends: 2},
		{name: "never takes notice: limited to the resends, then the fallback at once",
			f:       gracefulFake{svc: killed, probe: normal, alive: []bool{true}},
			resends: 2, window: window, calls: "shutdown,probe,wait,shutdown,probe,wait,shutdown,probe", sends: 3,
			why: "关机命令自己返回了，客体照常应答、没有关机的迹象，安卓没有开始关机"},
		{name: "one resend allowed",
			f:       gracefulFake{svc: killed, probe: normal, alive: []bool{true}},
			resends: 1, window: window, calls: "shutdown,probe,wait,shutdown,probe", sends: 2,
			why: "关机命令自己返回了，客体照常应答、没有关机的迹象，安卓没有开始关机"},
		{name: "shutdown under way (property set): not sent again",
			f:       gracefulFake{svc: killed, probe: probeOut("0userrequested", ""), alive: []bool{true}, exitsAt: "wait"},
			resends: 2, window: window, calls: "shutdown,probe,wait", sends: 1},
		{name: "adbd gone after the command: not sent again",
			f:       gracefulFake{svc: adb.Result{Code: 255}, probe: adbdGone, alive: []bool{true}, exitsAt: "wait"},
			resends: 2, window: window, calls: "shutdown,probe,wait", sends: 1},
		{name: "probe cut short: not sent again",
			f:       gracefulFake{svc: killed, probe: adb.Result{Out: "req="}, alive: []bool{true}, exitsAt: "wait"},
			resends: 2, window: window, calls: "shutdown,probe,wait", sends: 1},
		{name: "shutdown under way but qemu never exits: one command, the window is waited out",
			f:       gracefulFake{svc: adb.Result{Code: 255}, probe: probeOut("", "shutdown,userrequested"), alive: []bool{true}},
			resends: 2, window: window, calls: "shutdown,probe,wait", sends: 1, why: "5 秒内没有自己退出"},
		{name: "qemu exits during the pause: no second command",
			f:       gracefulFake{svc: killed, probe: normal, alive: []bool{true}, exitsAt: "wait"},
			resends: 2, window: window, calls: "shutdown,probe,wait,wait", sends: 1},
		{name: "no room for a pause in the window: the fallback at once",
			f:       gracefulFake{svc: killed, probe: normal, alive: []bool{true}},
			resends: 2, window: gap, calls: "shutdown,probe", sends: 1,
			why: "关机命令自己返回了，客体照常应答、没有关机的迹象，安卓没有开始关机"},
		{name: "resends switched off",
			f:       gracefulFake{svc: killed, probe: normal, alive: []bool{true}},
			resends: 0, window: window, calls: "shutdown,probe", sends: 1,
			why: "关机命令自己返回了，客体照常应答、没有关机的迹象，安卓没有开始关机"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			policy := DefaultPolicy()
			policy.Resends, policy.ResendGap = c.resends, gap
			f := c.f
			f.sleepShortWaits = true
			began := time.Now()
			why := policy.Graceful(logx.Nop(), 3, c.window, f.steps())
			if took := time.Since(began); took > 2*time.Second { // only the pauses take time
				t.Errorf("took %v", took)
			}
			if got := strings.Join(f.calls, ","); got != c.calls {
				t.Errorf("calls %s, want %s", got, c.calls)
			}
			if f.sends != c.sends {
				t.Errorf("%d shutdown commands, want %d", f.sends, c.sends)
			}
			if (c.why == "") != (why == "") || !strings.HasPrefix(why, c.why) {
				t.Errorf("why = %q, want %q", why, c.why)
			}
			// Nothing leaves the window: every pause and wait together with what the commands were given.
			var waited time.Duration
			for _, w := range f.waits {
				waited += w
			}
			for n, timeout := range f.svcTimeouts {
				if timeout <= 0 { // adb.Client reads that as its 20 s default
					t.Errorf("command %d got a limit of %v", n+1, timeout)
				}
			}
			if len(f.svcTimeouts) > 1 && f.svcTimeouts[1] > c.window-gap {
				t.Errorf("second command got %v of a %v window after one pause of %v", f.svcTimeouts[1], c.window, gap)
			}
			if waited > c.window {
				t.Errorf("waited %v in all, window %v", waited, c.window)
			}
			if len(f.waits) > 1 && f.waits[0] != gap {
				t.Errorf("first pause %v, want %v", f.waits[0], gap)
			}
			if c.sends > 1 && c.why != "" && !strings.Contains(why, fmt.Sprintf("关机命令一共发了 %d 次", c.sends)) {
				t.Errorf("why %q does not say it was sent %d times", why, c.sends)
			}
		})
	}
}

// A pause that takes longer than it was given must not end in a command with nothing left of the window: adb.Client
// takes a limit of 0 or less for its 20 s default, which would eat the time of the sync and the console kill after it.
// Woken with less than shutdownResendMinLeft left, or already past the deadline, with qemu still there: no second
// command, no adb call at all, straight to "did not exit within the window". The fake pause burns the time for real.
func TestGracefulShutdownResendNeedsRoom(t *testing.T) {
	const gap = 100 * time.Millisecond
	normal := probeOut("", "")
	killed := adb.Result{Code: 137}
	cases := []struct {
		name   string
		window time.Duration
		burn   time.Duration // what the pause takes
		sends  int
		why    string
	}{
		{"woken with less than the minimum left", time.Second, 950 * time.Millisecond, 1, "1 秒内没有自己退出"},
		{"woken past the deadline", time.Second, 1200 * time.Millisecond, 1, "1 秒内没有自己退出"},
		{"window already spent", 0, 0, 0, "0 秒内没有自己退出"},
		{"enough left: the second command goes out", 5 * time.Second, gap, 3, "关机命令自己返回了"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			policy := DefaultPolicy()
			policy.Resends, policy.ResendGap = 2, gap
			policy.ResendMinLeft = 200 * time.Millisecond
			f := gracefulFake{svc: killed, probe: normal, alive: []bool{true}, burnFirstWait: c.burn}
			why := policy.Graceful(logx.Nop(), 3, c.window, f.steps())
			if f.sends != c.sends || !strings.HasPrefix(why, c.why) {
				t.Errorf("%d commands (%s), why = %q; want %d, %q", f.sends, strings.Join(f.calls, ","), why, c.sends, c.why)
			}
			for n, timeout := range f.svcTimeouts {
				if timeout <= 0 {
					t.Errorf("command %d got a limit of %v", n+1, timeout)
				}
			}
		})
	}
}

// The probe counts against the window: it gets what the shutdown command left of it (at most ProbeTimeout),
// the wait after it the rest, and a command that ran all of the window leaves no probe.
func TestGracefulShutdownProbeWithinWindow(t *testing.T) {
	policy := DefaultPolicy()
	const window = 1500 * time.Millisecond
	f := gracefulFake{svcTakes: 600 * time.Millisecond, probe: adb.Result{Code: 255}, alive: []bool{true}}
	why := policy.Graceful(logx.Nop(), 3, window, f.steps())
	if f.probeFor > window-600*time.Millisecond || f.probeFor < window-time.Second {
		t.Errorf("probe within %v after a 600 ms command in a %v window", f.probeFor, window)
	}
	if f.waitFor > window-600*time.Millisecond || why != "2 秒内没有自己退出" {
		t.Errorf("waited %v (%q)", f.waitFor, why)
	}

	f = gracefulFake{svcTakes: 100 * time.Millisecond, alive: []bool{true}}
	why = policy.Graceful(logx.Nop(), 3, 50*time.Millisecond, f.steps())
	if got := strings.Join(f.calls, ","); got != "shutdown" || why != "0 秒内没有自己退出" {
		t.Errorf("no window left: calls %s, %q", got, why)
	}
}

func TestShutdownSign(t *testing.T) {
	cases := []struct {
		name string
		res  adb.Result
		want string // "" = not shutting down; a substring otherwise
	}{
		{"guest answers, nothing set", probeOut("", ""), ""},
		{"crlf", adb.Result{Out: "req=\r\nctl=\r\n" + ProbeEnd + "\r\n"}, ""},
		{"shutdown requested", probeOut("0userrequested", ""), "sys.shutdown.requested=0userrequested"},
		{"reboot requested", probeOut("1reboot", ""), "sys.shutdown.requested=1reboot"},
		{"powerctl", probeOut("", "shutdown,userrequested"), "sys.powerctl=shutdown,userrequested"},
		{"both", probeOut("0userrequested", "shutdown,userrequested"), "sys.shutdown.requested"},
		{"adbd gone", adb.Result{Code: 255, Out: "error: closed"}, "返回码 255"},
		{"offline", adb.Result{Code: 1, Out: "error: device offline"}, "device offline"},
		{"not found", adb.Result{Code: 1, Out: "adb: device 'emulator-20030' not found"}, "not found"},
		{"timeout", adb.Result{Code: -1, Out: "adb shell 超时（2 秒）"}, "超时"},
		{"0 with nothing", adb.Result{}, "没有跑完"},
		{"0 with an error text", adb.Result{Out: "error: closed"}, "没有跑完"},
		{"no end line", adb.Result{Out: "req=\nctl="}, "没有跑完"},
		{"no req line", adb.Result{Out: "ctl=\n" + ProbeEnd}, "没有跑完"},
		{"no ctl line", adb.Result{Out: "req=\n" + ProbeEnd}, "没有跑完"},
		{"cut short after a property", adb.Result{Out: "req=0userrequested"}, "没有跑完"},
	}
	for _, c := range cases {
		got := ShutdownSign(c.res)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: ShutdownSign = %q, want %q", c.name, got, c.want)
		}
	}
	if strings.Contains(ProbeCommand, "'") || !strings.Contains(ProbeCommand, "getprop sys.powerctl") ||
		!strings.Contains(ProbeCommand, "getprop sys.shutdown.requested") || strings.Contains(ProbeCommand, "su ") {
		t.Errorf("ProbeCommand = %q", ProbeCommand)
	}
}
