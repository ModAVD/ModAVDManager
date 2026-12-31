package diag

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestParseClocksource(t *testing.T) {
	cases := []struct {
		out, current, available, arch string
		ok                            bool
	}{
		{"tsc\n---\ntsc hpet acpi_pm \n---\nx86_64\n", "tsc", "tsc hpet acpi_pm", "x86_64", true},
		{"hpet\r\n---\r\ntsc hpet acpi_pm\r\n---\r\nx86_64\r\n", "hpet", "tsc hpet acpi_pm", "x86_64", true},
		{"arch_sys_counter\n---\narch_sys_counter\n---\naarch64\n", "arch_sys_counter", "arch_sys_counter", "aarch64", true},
		{"cat: /sys/devices/system/clocksource/clocksource0/current_clocksource: No such file or directory\n---\n---\nx86_64\n",
			"", "", "x86_64", false},
		{"error: device offline", "", "", "", false},
		{"", "", "", "", false},
	}
	for _, c := range cases {
		current, available, arch, ok := ParseClocksource(c.out)
		if current != c.current || available != c.available || arch != c.arch || ok != c.ok {
			t.Errorf("ParseClocksource(%q) = %q, %q, %q, %v; want %q, %q, %q, %v", c.out, current, available, arch, ok,
				c.current, c.available, c.arch, c.ok)
		}
	}
}

func TestX86Guest(t *testing.T) {
	arm := &avd.Ini{}
	arm.Set("abi.type", "arm64-v8a")
	for _, c := range []struct {
		arch string
		cfg  *avd.Ini
		want bool
	}{
		{"x86_64", nil, true},
		{"i686", nil, true},
		{"aarch64", nil, false},
		{"armv8l", nil, false},
		{"", nil, true},
		{"", arm, false},
		{"x86_64", arm, true},
	} {
		if got := X86Guest(c.arch, c.cfg); got != c.want {
			t.Errorf("X86Guest(%q, %v) = %v", c.arch, c.cfg, got)
		}
	}
}

type fakeClockGuest struct {
	status, kernel adb.Result
	ran            []string
}

func (g *fakeClockGuest) run(_ context.Context, _ int, command string, _ time.Duration) adb.Result {
	g.ran = append(g.ran, command)
	switch command {
	case ClocksourceScript:
		return g.status
	case ClocksourceKernelCommand:
		return g.kernel
	}
	return adb.Result{Code: 127, Out: "unexpected " + command}
}

type clockLine struct {
	level logx.Level
	msg   string
}

func clockService(t *testing.T) (*Service, *[]clockLine) {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var lines []clockLine
	s := &Service{Root: r, Log: logx.New(func(level logx.Level, msg string) { lines = append(lines, clockLine{level, msg}) })}
	return s, &lines
}

func readClockRecord(t *testing.T, s *Service, i int) ClocksourceRecord {
	t.Helper()
	b, err := os.ReadFile(s.ClocksourcePath(i))
	if err != nil {
		t.Fatal(err)
	}
	var rec ClocksourceRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func clockLogs(t *testing.T, s *Service) []string {
	t.Helper()
	entries, err := os.ReadDir(s.Root.LogsDir())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ClocksourceSuffix) {
			names = append(names, e.Name())
		}
	}
	return names
}

var clockNow = time.Date(2026, 11, 15, 10, 20, 30, 0, time.UTC)

func TestCheckClocksourceTSC(t *testing.T) {
	s, lines := clockService(t)
	g := &fakeClockGuest{status: adb.Result{Out: "tsc\n---\ntsc hpet acpi_pm\n---\nx86_64\n"}}
	s.Shell = g.run
	rec := s.CheckClocksource(t.Context(), 1, nil, clockNow)
	if len(g.ran) != 1 {
		t.Fatalf("ran %q", g.ran)
	}
	want := "实例 1 客体时钟源: tsc（可选 tsc hpet acpi_pm，客体 x86_64）"
	if len(*lines) != 1 || (*lines)[0].level != logx.Info || (*lines)[0].msg != want {
		t.Fatalf("log = %+v", *lines)
	}
	if got := readClockRecord(t, s, 1); got != rec || got.Clocksource != "tsc" || !got.X86 || got.KernelLog != "" ||
		got.At != "2026-11-15T10:20:30Z" {
		t.Errorf("record = %+v (returned %+v)", got, rec)
	}
	if n := clockLogs(t, s); len(n) != 0 {
		t.Errorf("kernel logs saved: %q", n)
	}
}

func TestEarlyClocksource(t *testing.T) {
	for _, c := range []struct {
		name, second, want        string
		classic, cancel, fallback bool
	}{
		{name: "calibrated", second: "tsc", want: "tsc"},
		{name: "still provisional", second: "tsc-early", want: "tsc-early"},
		{name: "actual fallback", second: "hpet", want: "hpet", fallback: true},
		{name: "retry offline", second: "offline"},
		{name: "classic", classic: true, second: "tsc", want: "tsc"},
		{name: "canceled", cancel: true, want: "tsc-early"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, lines := clockService(t)
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				start := time.Now()
				reads := 0
				s.Shell = func(callCtx context.Context, _ int, command string, timeout time.Duration) adb.Result {
					if command == NextClocksourceKernelCommand {
						return adb.Result{Out: "clocksource: Switched to clocksource hpet\n"}
					}
					if command != ClocksourceScript {
						t.Fatalf("unexpected command %q", command)
					}
					reads++
					source := "tsc-early"
					if reads == 2 {
						deadline, ok := callCtx.Deadline()
						if !ok || time.Until(deadline) != timeout || timeout != 2*time.Second {
							t.Errorf("retry timeout = %s, deadline = %v", timeout, deadline)
						}
						if c.second == "offline" {
							return adb.Result{Code: 1, Out: "error: device offline"}
						}
						source = c.second
					}
					if c.cancel {
						cancel()
					}
					return adb.Result{Out: source + "\n---\ntsc hpet\n---\nx86_64\n"}
				}
				inst := &avd.Instance{Index: 1}
				if c.classic {
					s.RecordClocksource(ctx, inst)
				} else {
					s.RecordNextClocksource(ctx, inst, true, "")
				}
				wantReads, wait := 2, time.Second
				if c.cancel {
					wantReads, wait = 1, 0
				}
				if at := readClockRecord(t, s, 1).At; at != start.Add(wait).Format(time.RFC3339) {
					t.Errorf("sample timestamp = %s", at)
				}
				if reads != wantReads || time.Since(start) != wait {
					t.Errorf("%d reads in %s, want %d in %s", reads, time.Since(start), wantReads, wait)
				}
			})
			rec := readClockRecord(t, s, 1)
			if rec.Clocksource != c.want || rec.Fallback() != c.fallback || (rec.KernelLog != "") != c.fallback {
				t.Errorf("record = %+v", rec)
			}
			if len(*lines) != 1 || ((*lines)[0].level == logx.Warn) != (c.fallback || c.want == "") {
				t.Errorf("log = %+v", *lines)
			}
		})
	}
}

func TestCheckClocksourceArm64(t *testing.T) {
	s, lines := clockService(t)
	g := &fakeClockGuest{status: adb.Result{Out: "arch_sys_counter\n---\narch_sys_counter\n---\naarch64\n"}}
	s.Shell = g.run
	rec := s.CheckClocksource(t.Context(), 2, nil, clockNow)
	if len(g.ran) != 1 || len(*lines) != 1 || (*lines)[0].level != logx.Info || rec.X86 || rec.Fallback() {
		t.Fatalf("ran %q, log %+v, record %+v", g.ran, *lines, rec)
	}
}

func TestCheckClocksourceFallbackSavesKernelLog(t *testing.T) {
	s, lines := clockService(t)
	kernel := strings.Join([]string{
		"11-15 10:19:01.000     0     0 I         : Linux version 6.1.23",
		"11-15 10:19:01.100     0     0 I         : tsc: Detected 4200.000 MHz processor",
		"11-15 10:19:02.000     0     0 I         : random: crng init done",
		"11-15 10:19:21.000     0     0 W         : clocksource: timekeeping watchdog on CPU3: hpet read-back delay of 412000ns, attempt 4, marking unstable",
		"11-15 10:19:21.001     0     0 W         : tsc: Marking TSC unstable due to clocksource watchdog",
		"11-15 10:19:21.002     0     0 I         : clocksource: Switched to clocksource hpet",
	}, "\r\n") + "\r\n"
	g := &fakeClockGuest{status: adb.Result{Out: "hpet\n---\ntsc hpet acpi_pm\n---\nx86_64\n"}, kernel: adb.Result{Out: kernel}}
	s.Shell = g.run
	rec := s.CheckClocksource(t.Context(), 3, nil, clockNow)
	if len(g.ran) != 2 || g.ran[1] != "su 0 logcat -b kernel -d" {
		t.Fatalf("ran %q", g.ran)
	}
	name := "mas_3-" + clockNow.Format("20060102-150405") + "-clocksource.txt"
	path := filepath.Join(s.Root.LogsDir(), name)
	if len(*lines) != 1 || (*lines)[0].level != logx.Warn {
		t.Fatalf("log = %+v", *lines)
	}
	msg := (*lines)[0].msg
	for _, part := range []string{"实例 3 客体时钟源是 hpet，不是 tsc（可选 tsc hpet acpi_pm，客体 x86_64）", "已存到 " + path,
		"原因行: ['11-15 10:19:21.000", "marking unstable'", "Marking TSC unstable due to clocksource watchdog'"} {
		if !strings.Contains(msg, part) {
			t.Errorf("warning lacks %q:\n%s", part, msg)
		}
	}
	if rec.KernelLog != name || !rec.Fallback() || readClockRecord(t, s, 3) != rec {
		t.Errorf("record = %+v", rec)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	filtered, full, ok := strings.Cut(text, "=== su 0 logcat -b kernel -d 全文")
	if !ok || !strings.Contains(filtered, "共 4 行") || strings.Contains(filtered, "crng init done") ||
		!strings.Contains(filtered, "Switched to clocksource hpet") || !strings.Contains(full, "crng init done") ||
		strings.Contains(text, "\r") {
		t.Errorf("saved file:\n%s", text)
	}
}

func TestClocksourceKernelLogBoundedAndPruned(t *testing.T) {
	s, _ := clockService(t)
	big := strings.Repeat("11-15 10:19:01.000 0 0 I : tsc: something about the clock 测试\n", ClocksourceKernelMax/40)
	g := &fakeClockGuest{status: adb.Result{Out: "hpet\n---\ntsc hpet\n---\nx86_64\n"}, kernel: adb.Result{Out: big}}
	other := filepath.Join(s.Root.LogsDir(), "mas_4-20261101-000000-clocksource.txt")
	if err := os.MkdirAll(s.Root.LogsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Shell = g.run
	for k := 0; k < ClocksourceKernelKeep+2; k++ {
		s.CheckClocksource(t.Context(), 3, nil, clockNow.Add(time.Duration(k)*time.Second))
	}
	names := clockLogs(t, s)
	if len(names) != ClocksourceKernelKeep+1 {
		t.Fatalf("kept %q", names)
	}
	for _, n := range names {
		if n == "mas_3-20261115-102030-clocksource.txt" || n == "mas_3-20261115-102031-clocksource.txt" {
			t.Errorf("oldest not pruned: %q", names)
		}
		st, err := os.Stat(filepath.Join(s.Root.LogsDir(), n))
		if err != nil || st.Size() > ClocksourceKernelMax {
			t.Errorf("%s: %v, %v bytes", n, err, st)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("another instance's file pruned: %v", err)
	}
}

func TestCheckClocksourceFailures(t *testing.T) {
	s, lines := clockService(t)
	g := &fakeClockGuest{status: adb.Result{Code: 1, Out: "error: device 'emulator-5554' not found"}}
	s.Shell = g.run
	rec := s.CheckClocksource(t.Context(), 1, nil, clockNow)
	if len(g.ran) != 1 || len(*lines) != 1 || (*lines)[0].level != logx.Warn ||
		!strings.HasPrefix((*lines)[0].msg, "实例 1 读不到客体时钟源（error: device") || rec.Clocksource != "" ||
		readClockRecord(t, s, 1).Error == "" {
		t.Fatalf("ran %q, log %+v, record %+v", g.ran, *lines, rec)
	}

	s, lines = clockService(t)
	g = &fakeClockGuest{status: adb.Result{Out: "hpet\n---\ntsc hpet\n---\nx86_64\n"},
		kernel: adb.Result{Code: 1, Out: "su: not found"}}
	s.Shell = g.run
	rec = s.CheckClocksource(t.Context(), 1, nil, clockNow)
	if len(*lines) != 1 || (*lines)[0].level != logx.Warn ||
		!strings.Contains((*lines)[0].msg, "客体内核日志没存下: 无法读取安卓内核日志\nlogcat -b kernel -d: su: not found") ||
		rec.KernelLog != "" || rec.Clocksource != "hpet" || len(clockLogs(t, s)) != 0 {
		t.Fatalf("log %+v, record %+v", *lines, rec)
	}
}

func TestCheckClocksourceRecordUnwritable(t *testing.T) {
	s, lines := clockService(t)
	if err := os.WriteFile(s.Root.AvdHome(), []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := &fakeClockGuest{status: adb.Result{Out: "tsc\n---\ntsc\n---\nx86_64\n"}}
	s.Shell = g.run
	s.CheckClocksource(t.Context(), 1, nil, clockNow)
	var warned int
	for _, l := range *lines {
		if l.level >= logx.Warn {
			warned++
		}
	}
	if warned != 0 || len(*lines) != 2 {
		t.Errorf("log = %s", fmt.Sprint(*lines))
	}
}

func TestClocksourceScriptRunsAsRoot(t *testing.T) {
	if !strings.HasPrefix(ClocksourceScript, "su 0 sh -c '") || !strings.HasSuffix(ClocksourceScript, "'") ||
		strings.Count(ClocksourceScript, "'") != 2 {
		t.Fatalf("ClocksourceScript must be one su 0 sh -c '…' command: %q", ClocksourceScript)
	}
}

func TestParseClocksourceDenied(t *testing.T) {
	out := "cat: /sys/devices/system/clocksource/clocksource0/current_clocksource: Permission denied\n---\n" +
		"cat: /sys/devices/system/clocksource/clocksource0/available_clocksource: Permission denied\n---\nx86_64\n"
	if current, _, arch, ok := ParseClocksource(out); ok || current != "" || arch != "x86_64" {
		t.Fatalf("denied read parsed as current=%q arch=%q ok=%v", current, arch, ok)
	}
}

// nextConsole is the emulator log of a new engine's boot: the engine's own lines between the guest's kernel console.
const nextConsole = "INFO         | Android emulator version 37\r\n" +
	"[    0.000000][    T0] Linux version 6.12.23-android16-5 (build@host) #1 SMP PREEMPT\r\n" +
	"[    0.000000][    T0] tsc: Fast TSC calibration using PIT\r\n" +
	"[    0.412000][    T1] clocksource: Switched to clocksource tsc-early\r\n" +
	"INFO         | tsc is only a word in the engine's own line\r\n" +
	"[    1.500000][   T11] random: crng init done\r\n"

func consoleFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mas_1-20261220-100000.log")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConsoleClocksource(t *testing.T) {
	const (
		tsc  = "[    1.611000][   T12] clocksource: Switched to clocksource tsc\r\n"
		hpet = "[50000.100000][   T12] clocksource: timekeeping watchdog on CPU3: hpet read-back delay of 412000ns, attempt 4, marking unstable\r\n" +
			"[50000.200000][   T12] clocksource: Switched to clocksource hpet\r\n"
	)
	for _, c := range []struct {
		name, text, current string
		lines               int
	}{
		{"tsc", nextConsole + tsc, "tsc", 3},
		{"provisional only", nextConsole, "", 2},
		{"fell back later", nextConsole + tsc + hpet, "hpet", 5},
		{"guest rebooted after a fallback", nextConsole + tsc + hpet + nextConsole + tsc, "tsc", 3},
		{"guest rebooted, not switched yet", nextConsole + tsc + nextConsole, "", 2},
		{"no kernel console", "INFO | clocksource: Switched to clocksource tsc\n", "", 0},
		{"empty", "", "", 0},
	} {
		current, lines := ConsoleClocksource(consoleFile(t, c.text))
		if current != c.current || len(lines) != c.lines {
			t.Errorf("%s: %q, %q; want %q and %d lines", c.name, current, lines, c.current, c.lines)
		}
	}
	for _, path := range []string{"", filepath.Join(t.TempDir(), "missing.log")} {
		if current, lines := ConsoleClocksource(path); current != "" || lines != nil {
			t.Errorf("%q: %q, %q", path, current, lines)
		}
	}
}

// The new engine's guest (ModAVD/ModAVD#821): read as root where the boot has root, without su on a Play image started
// without KernelSU, and from the kernel console in the emulator log when the guest does not tell. Its kernel log comes
// from dmesg: logd has no kernel buffer on a user build.
func TestCheckNextClocksource(t *testing.T) {
	const (
		rootTSC  = "tsc\n---\ntsc hpet acpi_pm\n---\nx86_64\n"
		rootHPET = "hpet\n---\ntsc hpet acpi_pm\n---\nx86_64\n"
		denied   = "cat: /sys/devices/system/clocksource/clocksource0/current_clocksource: Permission denied\n---\n" +
			"cat: /sys/devices/system/clocksource/clocksource0/available_clocksource: Permission denied\n---\nx86_64\n"
		switched = "[    1.611000][   T12] clocksource: Switched to clocksource "
		unstable = "[    9.000000][   T12] tsc: Marking TSC unstable due to clocksource watchdog\n"
	)
	for _, c := range []struct {
		name        string
		rooted      bool
		answer      adb.Result
		dmesg       adb.Result
		console     string
		ran         []string
		clocksource string
		fromConsole bool
		level       logx.Level
		says        []string
		saved       string // what the saved kernel log holds; "" when none is saved
	}{
		{name: "root", rooted: true, answer: adb.Result{Out: rootTSC}, console: nextConsole + switched + "hpet\n",
			ran: []string{ClocksourceScript}, clocksource: "tsc", level: logx.Info, says: []string{"客体时钟源: tsc（可选 tsc hpet acpi_pm"}},
		{name: "no root, readable", answer: adb.Result{Out: rootTSC}, ran: []string{NextClocksourceScript}, clocksource: "tsc",
			level: logx.Info, says: []string{"客体时钟源: tsc（可选"}},
		{name: "no root, denied", answer: adb.Result{Code: 1, Out: denied}, console: nextConsole + switched + "tsc\n",
			ran: []string{NextClocksourceScript}, clocksource: "tsc", fromConsole: true, level: logx.Info,
			says: []string{"客体时钟源: tsc（客体里读不到，取自模拟器日志里的内核输出）"}},
		{name: "su missing after all", rooted: true, answer: adb.Result{Code: 127, Out: "/system/bin/sh: su: inaccessible or not found"},
			console: nextConsole + switched + "tsc\n", ran: []string{ClocksourceScript}, clocksource: "tsc", fromConsole: true,
			level: logx.Info, says: []string{"取自模拟器日志"}},
		{name: "nothing tells", answer: adb.Result{Code: 1, Out: denied}, console: nextConsole, ran: []string{NextClocksourceScript},
			level: logx.Warn, says: []string{"读不到客体时钟源", "Permission denied"}},
		{name: "fallback, root", rooted: true, answer: adb.Result{Out: rootHPET}, dmesg: adb.Result{Out: unstable + "[   10.0] other\n"},
			ran: []string{ClocksourceScript, NextClocksourceKernelCommand}, clocksource: "hpet", level: logx.Warn,
			says: []string{"客体时钟源是 hpet，不是 tsc", "原因行", "Marking TSC unstable"}, saved: "=== su 0 dmesg 全文"},
		{name: "fallback, dmesg lost the reason", rooted: true, answer: adb.Result{Out: rootHPET},
			dmesg:   adb.Result{Out: "[   12.3] init: something\n[   12.4] clocksource: hpet: mask\n"},
			console: nextConsole + unstable + switched + "hpet\n", ran: []string{ClocksourceScript, NextClocksourceKernelCommand},
			clocksource: "hpet", level: logx.Warn, says: []string{"原因行", "Marking TSC unstable"},
			saved: "# 来源: adb shell su 0 dmesg，mas_1-20261220-100000.log；"},
		{name: "fallback, no reason anywhere", rooted: true, answer: adb.Result{Out: rootHPET}, dmesg: adb.Result{Out: switched + "hpet\n"},
			console: nextConsole + switched + "hpet\n", ran: []string{ClocksourceScript, NextClocksourceKernelCommand},
			clocksource: "hpet", level: logx.Warn, says: []string{"没找到停用 tsc 的原因行"}, saved: "# 来源: adb shell su 0 dmesg；"},
		{name: "fallback, dmesg lost every line", rooted: true, answer: adb.Result{Out: rootHPET}, dmesg: adb.Result{Out: "[   99.0] other\n"},
			console: nextConsole + switched + "hpet\n", ran: []string{ClocksourceScript, NextClocksourceKernelCommand},
			clocksource: "hpet", level: logx.Warn, says: []string{"没找到停用 tsc 的原因行"}, saved: "Switched to clocksource hpet"},
		{name: "fallback, dmesg refused", rooted: true, answer: adb.Result{Out: rootHPET}, dmesg: adb.Result{Code: 1, Out: "denied"},
			console: nextConsole + unstable + switched + "hpet\n", ran: []string{ClocksourceScript, NextClocksourceKernelCommand},
			clocksource: "hpet", level: logx.Warn, says: []string{"Marking TSC unstable"}, saved: "# 来源: mas_1-20261220-100000.log；"},
		{name: "fallback, no root", answer: adb.Result{Code: 1, Out: denied}, console: nextConsole + unstable + switched + "acpi_pm\n",
			ran: []string{NextClocksourceScript}, clocksource: "acpi_pm", fromConsole: true, level: logx.Warn,
			says: []string{"客体时钟源是 acpi_pm，不是 tsc（可选 ?，客体 x86_64）", "Marking TSC unstable"}, saved: "Switched to clocksource acpi_pm"},
		{name: "fallback, no kernel log", rooted: true, answer: adb.Result{Out: rootHPET}, dmesg: adb.Result{Code: 1},
			ran: []string{ClocksourceScript, NextClocksourceKernelCommand}, clocksource: "hpet", level: logx.Warn,
			says: []string{"客体内核日志没存下"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, lines := clockService(t)
			var ran []string
			s.Shell = func(_ context.Context, _ int, command string, _ time.Duration) adb.Result {
				ran = append(ran, command)
				if command == NextClocksourceKernelCommand {
					return c.dmesg
				}
				return c.answer
			}
			rec := s.CheckNextClocksource(t.Context(), 1, nil, c.rooted, consoleFile(t, c.console), clockNow)
			if !slices.Equal(ran, c.ran) {
				t.Errorf("ran %q, want %q", ran, c.ran)
			}
			if rec.Clocksource != c.clocksource || rec.Console != c.fromConsole || !rec.X86 || readClockRecord(t, s, 1) != rec {
				t.Errorf("record = %+v", rec)
			}
			if len(*lines) != 1 || (*lines)[0].level != c.level {
				t.Fatalf("log = %+v", *lines)
			}
			for _, part := range c.says {
				if !strings.Contains((*lines)[0].msg, part) {
					t.Errorf("log lacks %q: %s", part, (*lines)[0].msg)
				}
			}
			names := clockLogs(t, s)
			if c.saved == "" {
				if len(names) != 0 || rec.KernelLog != "" {
					t.Errorf("saved %q, record %+v", names, rec)
				}
				return
			}
			if len(names) != 1 || rec.KernelLog != names[0] {
				t.Fatalf("saved %q, record %+v", names, rec)
			}
			b, err := os.ReadFile(filepath.Join(s.Root.LogsDir(), names[0]))
			if err != nil || !strings.Contains(string(b), c.saved) || strings.Contains(string(b), "engine's own line") {
				t.Errorf("saved file (%v):\n%s", err, b)
			}
		})
	}
}

// Another start does not help where Windows runs with useplatformclock, and need not where the TSCs were apart
// (ModAVD/ModAVD#888).
func TestClocksourceAdvice(t *testing.T) {
	old := hostBootOptions
	t.Cleanup(func() { hostBootOptions = old })
	warp := []string{"[    0.351855] Measured 3556374 cycles TSC warp between CPUs, turning off TSC clock."}
	watchdog := []string{"tsc: Marking TSC unstable due to clocksource watchdog"}
	cases := []struct {
		name, options string
		err           error
		reasons       []string
		want          string
	}{
		{"platform clock", "HYPERVISORLAUNCHTYPE=AUTO  USEPLATFORMCLOCK", nil, warp, "bcdedit /deletevalue useplatformclock"},
		{"warp", "HYPERVISORLAUNCHTYPE=AUTO", nil, warp, "重开实例不一定能恢复"},
		{"watchdog", "", nil, watchdog, "关机再开才恢复"},
		{"options unreadable", "USEPLATFORMCLOCK", os.ErrPermission, nil, "关机再开才恢复"},
	}
	for _, c := range cases {
		hostBootOptions = func() (host.BootOptions, error) { return host.ParseBootOptions(c.options), c.err }
		if got := clocksourceAdvice(c.reasons); !strings.Contains(got, c.want) {
			t.Errorf("%s: %q does not say %q", c.name, got, c.want)
		}
	}
}
