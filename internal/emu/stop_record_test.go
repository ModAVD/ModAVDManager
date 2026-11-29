package emu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"modavd/internal/adb"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

// A trimmed dumpsys activity services dump (shape of ActiveServices.ServiceDumper; the class names are made up, only
// HGDownloadService is what the step looks for).
const hgDumpRunning = `ACTIVITY MANAGER SERVICES (dumpsys activity services)
  User 0 active services:
  * ServiceRecord{3f2a1b u0 com.hypergryph.arknights/com.hg.sdk.download.HGDownloadService}
    intent={cmp=com.hypergryph.arknights/com.hg.sdk.download.HGDownloadService}
    packageName=com.hypergryph.arknights
    app=ProcessRecord{77aa 4321:com.hypergryph.arknights:download/u0a120}
    isForeground=true foregroundId=1001 foregroundNoti=Notification(channel=download)
  * ServiceRecord{4b5c6d u0 com.hypergryph.arknights/com.hg.sdk.push.PushService}
    isForeground=false
  * ServiceRecord{5c6d7e u0 com.hypergryph.endfield/com.hg.sdk.download.HGDownloadService}
    app=ProcessRecord{88bb 5555:com.hypergryph.endfield/u0a130}

  Connection bindings to services:
  * ConnectionRecord{99cc u0 CR com.hypergryph.arknights/com.hg.sdk.download.HGDownloadService:@1234}
`

func TestParseHGDownloads(t *testing.T) {
	for _, c := range []struct {
		name    string
		out     string
		want    []hgDownload
		unknown bool
	}{
		{"two running", hgDumpRunning, []hgDownload{
			{"com.hypergryph.arknights", "com.hypergryph.arknights/com.hg.sdk.download.HGDownloadService", true},
			{"com.hypergryph.endfield", "com.hypergryph.endfield/com.hg.sdk.download.HGDownloadService", false},
		}, false},
		{"bilibili, short class, CRLF", "ACTIVITY MANAGER SERVICES (dumpsys activity services)\r\n  User 0 active services:\r\n" +
			"  * ServiceRecord{a1 u0 com.hypergryph.arknights.bilibili/.HGDownloadService}\r\n",
			[]hgDownload{{"com.hypergryph.arknights.bilibili", "com.hypergryph.arknights.bilibili/.HGDownloadService", false}}, false},
		{"not downloading", "ACTIVITY MANAGER SERVICES (dumpsys activity services)\n  (nothing)\n", nil, false},
		{"other services only", "ACTIVITY MANAGER SERVICES (dumpsys activity services)\n  User 0 active services:\n" +
			"  * ServiceRecord{4b5c6d u0 com.hypergryph.arknights/com.hg.sdk.push.PushService}\n", nil, false},
		// listed only as restarting / being destroyed: not running
		{"restarting", "ACTIVITY MANAGER SERVICES (dumpsys activity services)\n  Restarting services:\n" +
			"  * ServiceRecord{a1 u0 com.hypergryph.arknights/.HGDownloadService}\n  Destroying services:\n" +
			"  * ServiceRecord{a2 u0 com.hypergryph.endfield/.HGDownloadService}\n", nil, false},
		// active and pending: once
		{"twice", "ACTIVITY MANAGER SERVICES (dumpsys activity services)\n  User 0 active services:\n" +
			"  * ServiceRecord{a1 u0 com.hypergryph.arknights/.HGDownloadService}\n  Pending services:\n" +
			"  * ServiceRecord{a1 u0 com.hypergryph.arknights/.HGDownloadService}\n    isForeground=true\n",
			[]hgDownload{{"com.hypergryph.arknights", "com.hypergryph.arknights/.HGDownloadService", true}}, false},
		{"error text", "error: device offline", nil, true},
		{"cannot run", "/system/bin/sh: dumpsys: inaccessible or not found", nil, true},
		{"empty", "", nil, true},
	} {
		running, known := parseHGDownloads(c.out)
		if !slices.Equal(running, c.want) || known == c.unknown {
			t.Errorf("%s: %+v known %v; want %+v known %v", c.name, running, known, c.want, !c.unknown)
		}
	}
}

// fakeShutdownGuest answers the two guest commands of recordBeforeShutdown and records what ran with which timeout.
type fakeShutdownGuest struct {
	downloads, kernel adb.Result
	delay             time.Duration // each command takes this long
	ran               []string
	timeouts          []time.Duration
}

func (g *fakeShutdownGuest) run(command string, timeout time.Duration) adb.Result {
	g.ran = append(g.ran, command)
	g.timeouts = append(g.timeouts, timeout)
	time.Sleep(min(g.delay, timeout))
	switch command {
	case hgDownloadCommand:
		return g.downloads
	case clocksourceKernelCommand:
		return g.kernel
	}
	return adb.Result{Code: 127, Out: "unexpected " + command}
}

var shutdownNow = time.Date(2026, 11, 29, 21, 5, 7, 0, time.Local)

func linesAt(lines []clockLine, level logx.Level) []string {
	var out []string
	for _, l := range lines {
		if l.level == level {
			out = append(out, l.msg)
		}
	}
	return out
}

// A running download is a warning per game; none, or an answer that is not the dump, only a debug line. The kernel
// log is saved either way, with what the download check left of the budget.
func TestRecordBeforeShutdownDownloads(t *testing.T) {
	kernel := adb.Result{Out: "<6>[    0.000000] Linux version 6.1\n"}
	for _, c := range []struct {
		name  string
		res   adb.Result
		warns []string
		debug string
	}{
		{"downloading", adb.Result{Out: hgDumpRunning}, []string{
			"ModAVD 实例 2 关机时 com.hypergryph.arknights 正在下载（HGDownloadService 在跑），这次下载会被打断",
			"ModAVD 实例 2 关机时 com.hypergryph.endfield 正在下载（HGDownloadService 在跑），这次下载会被打断"},
			"关机时在跑的下载服务: com.hypergryph.arknights/com.hg.sdk.download.HGDownloadService，前台服务 true"},
		{"not downloading", adb.Result{Out: "ACTIVITY MANAGER SERVICES (dumpsys activity services)\n  (nothing)\n"}, nil,
			"ModAVD 实例 2 关机时没有游戏在下载（没有 HGDownloadService 在跑）"},
		{"unreadable", adb.Result{Out: "something else entirely"}, nil,
			"ModAVD 实例 2 关机前查不了游戏是不是在下载: something else entirely"},
		{"adb failed", adb.Result{Code: 1, Out: "error: closed\n"}, nil, "ModAVD 实例 2 关机前查不了游戏是不是在下载: error: closed"},
		{"adb failed, no output", adb.Result{Code: 255}, nil, "ModAVD 实例 2 关机前查不了游戏是不是在下载: 退出码 255"},
	} {
		m, lines := clockManager(t)
		g := &fakeShutdownGuest{downloads: c.res, kernel: kernel}
		m.recordBeforeShutdown(2, 3*time.Second, g.run, func() time.Time { return shutdownNow })
		if !slices.Equal(linesAt(*lines, logx.Warn), c.warns) {
			t.Errorf("%s: warnings %q", c.name, linesAt(*lines, logx.Warn))
		}
		if debug := strings.Join(linesAt(*lines, logx.Debug), "\n"); !strings.Contains(debug, c.debug) ||
			!strings.Contains(debug, "关机前的客体内核日志已存到 ") {
			t.Errorf("%s: debug lines %q", c.name, debug)
		}
		if !slices.Equal(g.ran, []string{hgDownloadCommand, clocksourceKernelCommand}) {
			t.Errorf("%s: ran %q", c.name, g.ran)
		}
		if g.timeouts[0] != hgDownloadTimeout || g.timeouts[1] > 3*time.Second || g.timeouts[1] < 2*time.Second {
			t.Errorf("%s: timeouts %v", c.name, g.timeouts)
		}
	}
	// A guest command that is a fixed line: nothing for the outer shell to expand, nothing piped in the guest.
	if strings.ContainsAny(hgDownloadCommand, "$|;&'\"`") {
		t.Errorf("hgDownloadCommand = %q", hgDownloadCommand)
	}
}

// The budget bounds both commands: a small one goes to the download check alone, and a slow download check leaves
// the kernel log out rather than overrunning.
func TestRecordBeforeShutdownBudget(t *testing.T) {
	m, lines := clockManager(t)
	g := &fakeShutdownGuest{downloads: adb.Result{Out: "(nothing)"}, kernel: adb.Result{Out: "x\n"}}
	m.recordBeforeShutdown(2, 400*time.Millisecond, g.run, time.Now)
	if !slices.Equal(g.ran, []string{hgDownloadCommand}) || g.timeouts[0] != 400*time.Millisecond {
		t.Fatalf("small budget: ran %q %v", g.ran, g.timeouts)
	}
	if !strings.Contains(strings.Join(linesAt(*lines, logx.Debug), "\n"), "关机前没时间存内核日志了") {
		t.Fatalf("small budget: %v", *lines)
	}
	if _, err := os.Stat(m.Root.LogsDir()); !os.IsNotExist(err) {
		t.Fatalf("small budget: logs dir %v", err)
	}

	m, lines = clockManager(t)
	g = &fakeShutdownGuest{downloads: adb.Result{Out: "(nothing)"}, delay: time.Second}
	started := time.Now()
	m.recordBeforeShutdown(2, 1200*time.Millisecond, g.run, time.Now)
	if d := time.Since(started); d > 1500*time.Millisecond || !slices.Equal(g.ran, []string{hgDownloadCommand}) {
		t.Fatalf("slow check: %v, ran %q", d, g.ran)
	}
	if len(linesAt(*lines, logx.Warn)) != 0 {
		t.Fatalf("slow check warned: %v", *lines)
	}
}

// A kernel log that cannot be read (adb failed, an empty answer) is a debug line and leaves no file.
func TestRecordBeforeShutdownKernelUnread(t *testing.T) {
	for _, kernel := range []adb.Result{{Code: 1, Out: "su: not found"}, {Out: " \n"}} {
		m, lines := clockManager(t)
		g := &fakeShutdownGuest{downloads: adb.Result{Out: "(nothing)"}, kernel: kernel}
		m.recordBeforeShutdown(2, 3*time.Second, g.run, time.Now)
		if debug := strings.Join(linesAt(*lines, logx.Debug), "\n"); !strings.Contains(debug, "ModAVD 实例 2 关机前的客体内核日志没存下: logcat -b kernel -d: ") {
			t.Errorf("%+v: %q", kernel, debug)
		}
		if len(linesAt(*lines, logx.Warn)) != 0 {
			t.Errorf("%+v: warned %v", kernel, *lines)
		}
		if entries, _ := os.ReadDir(m.Root.LogsDir()); len(entries) != 0 {
			t.Errorf("%+v: wrote %v", kernel, entries)
		}
	}
}

// The file: the agreed name (the problem report collects it), the comment line, an empty line, the log with LF.
func TestSaveShutdownKernelLog(t *testing.T) {
	m, _ := clockManager(t)
	path, err := m.saveShutdownKernelLog(3, adb.Result{Out: "<6>[    0.000000] a\r\n<3>[   12.5] EXT4-fs error\r\n"}, shutdownNow)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(m.Root.LogsDir(), "mas_3-20261129-210507-kernel.txt"); path != want {
		t.Fatalf("path %s, want %s", path, want)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# 实例 3 关机前的客体内核日志，读于 " + shutdownNow.Format(time.RFC3339) + "；来源 adb shell su 0 logcat -b kernel -d\n" +
		"\n<6>[    0.000000] a\n<3>[   12.5] EXT4-fs error\n"
	if string(b) != want {
		t.Fatalf("content %q\nwant %q", b, want)
	}
	// not one of the start logs the problem report takes by name (report.logName), nor a clock source log
	// (report.logName, copied: the report package is not imported here)
	logName := regexp.MustCompile(`(?i)^(?:logcat-)?(.+)-[0-9]{8}-[0-9]{6}\.(?:log|txt)$`)
	if logName.MatchString(filepath.Base(path)) {
		t.Fatalf("%s matches the start log pattern", filepath.Base(path))
	}
}

// More than 4 MiB: the newest part stays, cut at a line start, with a line saying how much was cut; the whole file
// stays within the limit.
func TestShutdownKernelLogContentTruncates(t *testing.T) {
	var log strings.Builder
	for k := 0; log.Len() < shutdownKernelLogMax+300<<10; k++ {
		fmt.Fprintf(&log, "<6>[%10d.000000] 第 %d 行 kernel line\n", k, k)
	}
	full := log.String()
	b := shutdownKernelLogContent(1, full, shutdownNow, shutdownKernelLogMax)
	if len(b) > shutdownKernelLogMax {
		t.Fatalf("%d bytes, over %d", len(b), shutdownKernelLogMax)
	}
	if len(b) < shutdownKernelLogMax-200 {
		t.Fatalf("%d bytes, wasted room", len(b))
	}
	lines := strings.SplitN(string(b), "\n", 4)
	if !strings.HasPrefix(lines[0], "# 实例 1 关机前的客体内核日志，读于 ") || lines[2] != "" {
		t.Fatalf("head %q", lines[:3])
	}
	body := lines[3]
	cut := len(full) - len(body)
	if wantNote := fmt.Sprintf("# 原文 %d 字节，超过上限 %d 字节，截掉了最旧的 %d 字节", len(full), shutdownKernelLogMax, cut); lines[1] != wantNote {
		t.Fatalf("note %q, want %q", lines[1], wantNote)
	}
	if !strings.HasSuffix(full, body) || !strings.HasPrefix(body, "<6>[") || full[cut-1] != '\n' {
		t.Fatalf("kept part does not start at a line of the newest part: %q", body[:40])
	}

	// one huge line: cut at a character start, still within the limit
	huge := strings.Repeat("内核", 200)
	b = shutdownKernelLogContent(1, huge, shutdownNow, 600)
	if len(b) > 600 || !strings.HasSuffix(huge, string(b[strings.LastIndex(string(b), "\n\n")+2:])) {
		t.Fatalf("huge line: %d bytes %q", len(b), b)
	}
	if s := string(b); !strings.Contains(s, "截掉了最旧的") || !utf8.ValidString(s) {
		t.Fatalf("huge line: %q", s)
	}
}

// Five per instance are kept, by the time in the name; other instances, the clock source logs and other files stay.
func TestShutdownKernelLogKeepsFive(t *testing.T) {
	m, _ := clockManager(t)
	dir := m.Root.LogsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	others := []string{"mas_4-20261101-000000-kernel.txt", "mas_3-20261101-000000-clocksource.txt",
		"mas_3-20261101-000000.log", "mas_3-x-kernel.txt"}
	for _, n := range others {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for k := range 7 {
		if _, err := m.saveShutdownKernelLog(3, adb.Result{Out: "k\n"}, shutdownNow.Add(time.Duration(k)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, e := range entries {
		kept = append(kept, e.Name())
	}
	want := append([]string{}, others...)
	for k := 2; k < 7; k++ {
		want = append(want, "mas_3-"+shutdownNow.Add(time.Duration(k)*time.Second).Format("20060102-150405")+"-kernel.txt")
	}
	slices.Sort(kept)
	slices.Sort(want)
	if !slices.Equal(kept, want) {
		t.Fatalf("kept %q\nwant %q", kept, want)
	}
}

// The step's budget leaves Android at least its worst-case window whatever prepare, HOME (and the wait after it) and
// the sync before the shutdown command take, and the whole graceful path still fits stopBudget (TestGracefulBudget's
// arithmetic is unchanged: the fallback starts at gracefulDeadline at the latest).
func TestBeforeShutdownBudget(t *testing.T) {
	if homeWait != 2*time.Second || beforeShutdownMax != 4*time.Second {
		t.Fatalf("homeWait %v, beforeShutdownMax %v; check the shutdown constants", homeWait, beforeShutdownMax)
	}
	for _, c := range []struct{ elapsed, want time.Duration }{
		{0, 4 * time.Second},
		{50 * time.Millisecond, 3950 * time.Millisecond},
		{3 * time.Second, time.Second},
		{adbServerStartOnClose, 0},
	} {
		if got := beforeShutdownBudget(c.elapsed); got != c.want {
			t.Errorf("beforeShutdownBudget(%v) = %v, want %v", c.elapsed, got, c.want)
		}
	}
	after := homeTimeout + homeWait + shutdownSyncTimeout
	for prepare := time.Duration(0); prepare <= adbServerStartOnClose; prepare += 100 * time.Millisecond {
		step := beforeShutdownBudget(prepare)
		if step < beforeShutdownMin {
			step = 0 // skipped
		} else {
			step += beforeShutdownGrace / 10 // the step returning a little after its budget
		}
		if window := gracefulWindow(prepare + step + after); window < gracefulWindowMin-beforeShutdownGrace/10 {
			t.Errorf("prepare %v, step %v: Android gets %v", prepare, step, window)
		}
	}
}

// beforeShutdown: a step that overruns is left behind after budget + grace and the stop goes on; a nil step and a
// budget below the minimum do nothing; a cancel is errs.Canceled.
func TestBeforeShutdownStep(t *testing.T) {
	savedMax, savedGrace := beforeShutdownMax, beforeShutdownGrace
	t.Cleanup(func() { beforeShutdownMax, beforeShutdownGrace = savedMax, savedGrace })
	beforeShutdownMax, beforeShutdownGrace = 1200*time.Millisecond, 200*time.Millisecond

	release := make(chan struct{})
	defer close(release)
	var got time.Duration
	c := &logx.Collector{}
	var debug []string
	log := logx.New(c.Sink(), func(level logx.Level, msg string) {
		if level == logx.Debug {
			debug = append(debug, msg)
		}
	})
	started := time.Now()
	err := beforeShutdown(context.Background(), log, 3, 0, func(budget time.Duration) { got = budget; <-release })
	if d := time.Since(started); err != nil || d < 1400*time.Millisecond || d > 2500*time.Millisecond {
		t.Fatalf("hung step: %v after %v", err, d)
	}
	if got != 1200*time.Millisecond || len(c.Messages()) != 0 || len(debug) != 1 || !strings.Contains(debug[0], "没做完，不等了，照常关机") {
		t.Fatalf("hung step: budget %v, warnings %q, debug %q", got, c.Messages(), debug)
	}

	if err := beforeShutdown(context.Background(), logx.Nop(), 3, 0, nil); err != nil {
		t.Fatalf("nil step: %v", err)
	}
	ran := false
	if err := beforeShutdown(context.Background(), logx.Nop(), 3, 10*time.Second, func(time.Duration) { ran = true }); err != nil || ran {
		t.Fatalf("no time left: %v, ran %v", err, ran)
	}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	started = time.Now()
	err = beforeShutdown(ctx, logx.Nop(), 3, 0, func(time.Duration) { <-release })
	if errs.CodeOf(err) != errs.Canceled || time.Since(started) > time.Second {
		t.Fatalf("canceled: %v after %v", err, time.Since(started))
	}
}
