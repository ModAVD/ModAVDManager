package boot

import (
	"context"
	"errors"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"strings"
	"testing"
	"time"
)

// TestSetupMarkerMatches: only the exact qemu process of the boot the marker names (PID + creation time), or, while
// only its emulator.exe is recorded, a child of that emulator.exe that is not older than it.
func TestSetupMarkerMatches(t *testing.T) {
	q := host.Process{PID: 4000, PPID: 3000, Name: "qemu-system-x86_64-headless.exe", Created: 1_000_500}
	full := SetupMarker{QemuPID: 4000, QemuCreated: 1_000_500, EmulatorPID: 3000, EmulatorCreated: 1_000_000}
	early := SetupMarker{EmulatorPID: 3000, EmulatorCreated: 1_000_000}
	cases := []struct {
		name string
		mk   SetupMarker
		q    host.Process
		want bool
	}{
		{"same qemu", full, q, true},
		{"reused pid", full, host.Process{PID: 4000, PPID: 3000, Created: 2_000_000}, false},
		{"other qemu", full, host.Process{PID: 4100, PPID: 3000, Created: 1_000_500}, false},
		// qemu recorded: the parent rule no longer applies (another qemu of the same emulator.exe is no match)
		{"recorded qemu wins", full, host.Process{PID: 4100, PPID: 3000, Created: 1_000_600}, false},
		{"child of the emulator", early, q, true},
		{"child of another emulator", early, host.Process{PID: 4000, PPID: 3100, Created: 1_000_500}, false},
		{"older than the emulator", early, host.Process{PID: 4000, PPID: 3000, Created: 999_000}, false},
		{"creation time unknown", full, host.Process{PID: 4000, PPID: 3000}, false},
		{"empty marker", SetupMarker{}, q, false},
		{"emulator creation unknown", SetupMarker{EmulatorPID: 3000}, q, false},
	}
	for _, c := range cases {
		if got := c.mk.Matches(c.q); got != c.want {
			t.Errorf("%s: matches = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestSetupMarkerWindow: the window of a start counts its own boot timeout, never less than the default one.
func TestSetupMarkerWindow(t *testing.T) {
	// contract.DefaultBootTimeout (5 min) + 10 min: the default window, and the fallback for markers without valid_until
	if SetupMarkerMaxAge != 15*time.Minute || SetupMarkerGrace != 10*time.Minute {
		t.Fatalf("SetupMarkerMaxAge = %v, SetupMarkerGrace = %v", SetupMarkerMaxAge, SetupMarkerGrace)
	}
	cases := []struct{ timeout, want time.Duration }{
		{contract.DefaultBootTimeout, 15 * time.Minute},
		{time.Minute, 15 * time.Minute}, // a quick timeout keeps the time to call start again
		{contract.DefaultBootTimeout + time.Second, 15*time.Minute + time.Second},
		{30 * time.Minute, 40 * time.Minute},
		{time.Hour, 70 * time.Minute}, // MCP's largest timeout_s
	}
	for _, c := range cases {
		if got := Window(c.timeout); got != c.want {
			t.Errorf("Window(%v) = %v, want %v", c.timeout, got, c.want)
		}
	}
}

// TestClockText: local HH:MM, the date only when it is another day; seconds are cut, never rounded up.
func TestClockText(t *testing.T) {
	now := time.Date(2026, 10, 28, 18, 0, 0, 0, time.Local)
	cases := []struct {
		t    time.Time
		want string
	}{
		{time.Date(2026, 10, 28, 18, 15, 59, 0, time.Local), "18:15"},
		{time.Date(2026, 10, 28, 9, 5, 0, 0, time.Local), "09:05"},
		{time.Date(2026, 10, 29, 0, 5, 0, 0, time.Local), "10 月 29 日 00:05"},
		{time.Date(2027, 1, 2, 3, 4, 0, 0, time.Local), "1 月 2 日 03:04"},
		{time.Time{}, ""},
	}
	for _, c := range cases {
		if got := ClockText(c.t, now); got != c.want {
			t.Errorf("ClockText(%v) = %q, want %q", c.t, got, c.want)
		}
	}
	// the zone of t does not matter: it is shown as local time
	if got := ClockText(time.Date(2026, 10, 28, 18, 15, 0, 0, time.Local).UTC(), now); got != "18:15" {
		t.Errorf("UTC input = %q", got)
	}
}

func TestWithSetupAdvice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
	now := time.Date(2026, 10, 28, 18, 0, 0, 0, time.Local)
	advice := Advice(now.Add(25*time.Minute), now)
	err := WithAdvice(canceled, advice)
	e := errs.As(err)
	if e.Code != errs.Canceled || e.Advice != advice || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %+v (cause kept: %v)", e, errors.Is(err, context.Canceled))
	}
	if !strings.Contains(err.Error(), "再启动一次这个实例") {
		t.Errorf("message = %q", err.Error())
	}
	if errs.As(canceled).Advice != "" {
		t.Error("the original error was changed")
	}

	timeout := errs.New(errs.Timeout, "启动超时").WithAdvice("先看日志")
	if got := errs.As(WithAdvice(timeout, advice)); got.Code != errs.Timeout || got.Advice != "先看日志；"+advice {
		t.Errorf("timeout: %+v", got)
	}
	// the emulator is gone: nothing to finish
	gone := errs.New(errs.LaunchFailed, "退出了")
	if got := WithAdvice(gone, advice); got != error(gone) || gone.Advice != "" {
		t.Errorf("launch failed: %v", got)
	}
	oom := errs.New(errs.InsufficientMemory, "内存不足").WithAdvice("关程序")
	if got := WithAdvice(oom, advice); got != error(oom) || oom.Advice != "关程序" {
		t.Errorf("insufficient memory: %v", got)
	}
	if WithAdvice(nil, advice) != nil {
		t.Error("nil error")
	}
}

// TestSetupAdvice: the advice names the marker's actual deadline as local time (a long timeout_s gives a later one),
// says that after it the fix waits for the next boot, and that the zygote restart waits for an empty foreground and
// no install.
func TestSetupAdvice(t *testing.T) {
	now := time.Date(2026, 10, 28, 18, 0, 0, 0, time.Local)
	const rules = "挂这些补丁要重启 zygote，只在前台没有应用、也没有安装正在进行时才挂"
	cases := []struct {
		name  string
		until time.Time
		has   []string
		not   []string
	}{
		{"default timeout", now.Add(12 * time.Minute), []string{"模拟器没有关：在 18:12 前再启动一次这个实例，就会接着做完这次开机后的设置",
			"过了这个时间客体库补丁就等下次开机再挂", rules}, []string{"15 分钟"}},
		// a start with timeout_s 1800 that timed out: qemu start + 30 + 10 min
		{"30 min timeout", now.Add(10*time.Minute + 30*time.Second), []string{"在 18:10 前再启动一次这个实例", rules}, nil},
		{"past midnight", time.Date(2026, 10, 29, 0, 20, 0, 0, time.Local), []string{"在 10 月 29 日 00:20 前再启动一次这个实例"}, nil},
		{"deadline passed", now.Add(-time.Minute), []string{"模拟器没有关；这次开机接着做设置的期限（17:59）已过，客体库补丁等下次开机再挂"},
			[]string{"前再启动一次"}},
		{"deadline unknown", time.Time{}, []string{"再启动一次这个实例，就会接着做完这次开机后的设置", rules}, []string{"前再启动一次"}},
	}
	for _, c := range cases {
		got := Advice(c.until, now)
		for _, s := range c.has {
			if !strings.Contains(got, s) {
				t.Errorf("%s: advice lacks %q: %s", c.name, s, got)
			}
		}
		for _, s := range c.not {
			if strings.Contains(got, s) {
				t.Errorf("%s: advice has %q: %s", c.name, s, got)
			}
		}
	}
}
