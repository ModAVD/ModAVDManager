package report

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// adbWith is a fake adb server with one device whose shell and exec services answer the test's commands; the
// screenshot is always a valid PNG.
func adbWith(t *testing.T, shell map[string]scenarioShell, exec map[string]struct{ B64 string }) *fakeAdb {
	t.Helper()
	if exec == nil {
		exec = map[string]struct{ B64 string }{}
	}
	if _, ok := exec["screencap -p"]; !ok {
		exec["screencap -p"] = struct{ B64 string }{B64: base64.StdEncoding.EncodeToString(livePng)}
	}
	adb := startFakeAdb(t, scenarioAdb{
		Devices: "emulator-20010\tdevice\n",
		Serials: map[string]scenarioSerial{"emulator-20010": {Features: "shell_v2", Shell: shell, Exec: exec}},
	})
	guardDials(t, adb.port())
	return adb
}

// dropboxAdb is adbWith with only the shell commands.
func dropboxAdb(t *testing.T, shell map[string]scenarioShell) *fakeAdb {
	t.Helper()
	return adbWith(t, shell, nil)
}

// runningCollector is a collector that sees mas_1 running on emulator-20010 (a verified registration).
func runningCollector(t *testing.T, adb *fakeAdb) *collector {
	t.Helper()
	la := testutil.TempDir(t)
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7901, Name: "qemu-system-x86_64.exe", CommandLine: `qemu -avd mas_1 -ports 20010,20011`, Started: pastStart()},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la})
	writeRegistration(t, la, 7901, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 1 {
		t.Fatalf("running = %+v", c.running)
	}
	return c
}

// setDropboxLimits lowers the dropbox limits for one test.
func setDropboxLimits(t *testing.T, maxBytes int64, maxEntries int, timeout time.Duration) {
	t.Helper()
	b, e, o := dropboxMaxBytes, dropboxMaxEntries, dropboxTimeout
	dropboxMaxBytes, dropboxMaxEntries, dropboxTimeout = maxBytes, maxEntries, timeout
	t.Cleanup(func() { dropboxMaxBytes, dropboxMaxEntries, dropboxTimeout = b, e, o })
}

const dropboxListing = `Drop box contents: 6 entries
Max entries: 1000
Low priority rate limit period: 0 ms
Low priority tags: null

2025-12-01 00:00:00 data_app_crash (text, 10 bytes)
2026-01-10 07:59:00 data_app_crash (text, 120 bytes)
2026-01-10 08:00:00 data_app_anr (text, 80 bytes)
2026-01-10 08:01:00 SYSTEM_TOMBSTONE (text, 50 bytes)
2026-01-10 08:02:00 data_app_wtf (text, 999 bytes)
2026-01-10 08:03:00 system_server_watchdog (compressed text, 60 bytes)

Usage: dumpsys dropbox [--print|--file] [YYYY-mm-dd] [HH:MM:SS] [tag]
`

func dropboxPrint(stamp, tag, body string) scenarioShell {
	return scenarioShell{Out: "========================================\n" + stamp + " " + tag + " (text, " + strconv.Itoa(len(body)) + " bytes)\n" + body + "\n"}
}

func TestParseDropboxListing(t *testing.T) {
	got := parseDropboxListing(dropboxListing)
	want := []dropboxEntry{
		{stamp: "2025-12-01 00:00:00", tag: "data_app_crash", size: 10},
		{stamp: "2026-01-10 07:59:00", tag: "data_app_crash", size: 120},
		{stamp: "2026-01-10 08:00:00", tag: "data_app_anr", size: 80},
		{stamp: "2026-01-10 08:01:00", tag: "SYSTEM_TOMBSTONE", size: 50},
		{stamp: "2026-01-10 08:02:00", tag: "data_app_wtf", size: 999},
		{stamp: "2026-01-10 08:03:00", tag: "system_server_watchdog", size: 60},
	}
	if len(got) != len(want) {
		t.Fatalf("parsed %d entries, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	// no file / lost contents are not entries with a body
	if got := parseDropboxListing("2026-01-10 08:00:00 data_app_crash (no file)\n2026-01-10 08:01:00 data_app_anr (contents lost)\n"); len(got) != 0 {
		t.Errorf("parsed %+v", got)
	}
}

func TestSelectDropboxFiltersTagAndAge(t *testing.T) {
	all := parseDropboxListing(dropboxListing)
	taken := selectDropbox(all, "2026-01-07 09:00:00")
	var tags []string
	for _, e := range taken {
		tags = append(tags, e.stamp+" "+e.tag)
	}
	want := []string{
		"2026-01-10 08:03:00 system_server_watchdog",
		"2026-01-10 08:01:00 SYSTEM_TOMBSTONE",
		"2026-01-10 08:00:00 data_app_anr",
		"2026-01-10 07:59:00 data_app_crash",
	}
	if strings.Join(tags, "\n") != strings.Join(want, "\n") {
		t.Errorf("taken %q, want %q", tags, want)
	}
}

// The records are read with the ordinary shell (never su), only for the wanted tags and the last 3 days, and the
// summary counts them.
func TestDropboxCollectsWithoutRoot(t *testing.T) {
	shell := map[string]scenarioShell{
		"dumpsys dropbox":           {Out: dropboxListing},
		"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"},
		"dumpsys dropbox --print 2026-01-10 08:03:00 system_server_watchdog": dropboxPrint("2026-01-10 08:03:00", "system_server_watchdog", "watchdog body"),
		"dumpsys dropbox --print 2026-01-10 08:01:00 SYSTEM_TOMBSTONE":       dropboxPrint("2026-01-10 08:01:00", "SYSTEM_TOMBSTONE", "tombstone body"),
		"dumpsys dropbox --print 2026-01-10 08:00:00 data_app_anr":           dropboxPrint("2026-01-10 08:00:00", "data_app_anr", "anr body"),
		"dumpsys dropbox --print 2026-01-10 07:59:00 data_app_crash":         dropboxPrint("2026-01-10 07:59:00", "data_app_crash", "crash body"),
	}
	adb := dropboxAdb(t, shell)
	c := runningCollector(t, adb)
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(c.stage, "crash", "android", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{"watchdog body", "tombstone body", "anr body", "crash body", "# 时间基准：设备时间"} {
		if !strings.Contains(text, want) {
			t.Errorf("dropbox file misses %q:\n%s", want, text)
		}
	}
	counts, err := os.ReadFile(filepath.Join(c.stage, "live", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# 找到 4 条，取回 4 条", "# 按类别：data_app_crash 1、data_app_anr 1"} {
		if !strings.Contains(string(counts), want) {
			t.Errorf("live counts miss %q:\n%s", want, counts)
		}
	}
	if strings.Contains(string(counts), "crash body") {
		t.Errorf("live folder keeps the raw text:\n%s", counts)
	}
	summary := strings.Join(c.lines, "\n")
	wantLine := "  dropbox：采到 4 条（data_app_crash 1、data_app_anr 1、system_server_watchdog 1、SYSTEM_TOMBSTONE 1）"
	if !strings.Contains(summary, wantLine) {
		t.Errorf("summary misses %q:\n%s", wantLine, summary)
	}
	_, reqs := adb.seen()
	for _, r := range reqs {
		if strings.Contains(r, "dropbox") && strings.Contains(r, "su ") {
			t.Errorf("dropbox used su: %q", r)
		}
		if strings.Contains(r, "2025-12-01") || strings.Contains(r, "data_app_wtf") {
			t.Errorf("took an unwanted entry: %q", r)
		}
	}
}

// The new engine's instances are collected the same way (its registration directory instead of the classic one).
func TestDropboxCollectsForNextEngine(t *testing.T) {
	needNextEngine(t)
	stamp := "2026-01-10 08:00:00"
	shell := map[string]scenarioShell{
		"dumpsys dropbox":           {Out: stamp + " data_app_crash (text, 10 bytes)\n"},
		"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"},
		"dumpsys dropbox --print " + stamp + " data_app_crash": dropboxPrint(stamp, "data_app_crash", "next engine crash"),
	}
	adb := dropboxAdb(t, shell)
	c := liveOwnershipCollector(t, adb, []Process{
		{PID: 7902, Name: "qemu-system-x86_64.exe", CommandLine: `qemu -avd mas_1 -ports 20010,20011`, Started: pastStart()},
	}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
	c.engines[1] = engine.Next
	writeRegistrationIn(t, filepath.Join(c.root, "runtime", "next", "localappdata", "Temp", "avd", "running"), 7902,
		filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 1 {
		t.Fatalf("running = %+v", c.running)
	}
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(c.stage, "crash", "android", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "next engine crash") {
		t.Errorf("next engine's dropbox not collected:\n%s", b)
	}
}

func TestDropboxNoRecords(t *testing.T) {
	shell := map[string]scenarioShell{
		"dumpsys dropbox":           {Out: "Drop box contents: 0 entries\nMax entries: 1000\n\n(No entries found.)\n"},
		"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"},
	}
	c := runningCollector(t, dropboxAdb(t, shell))
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "  dropbox：没有崩溃或无响应记录") {
		t.Errorf("summary:\n%s", out)
	}
	for _, p := range []string{
		filepath.Join(c.stage, "live", "mas_1-dropbox.txt"),
		filepath.Join(c.stage, "crash", "android", "mas_1-dropbox.txt"),
	} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "# 没有崩溃或无响应记录") {
			t.Errorf("%s:\n%s", p, b)
		}
	}
}

func TestDropboxCountTruncation(t *testing.T) {
	setDropboxLimits(t, dropboxMaxBytes, 2, dropboxTimeout)
	var listing strings.Builder
	shell := map[string]scenarioShell{"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"}}
	for i := 0; i < 5; i++ {
		stamp := "2026-01-10 08:0" + strconv.Itoa(i) + ":00"
		listing.WriteString(stamp + " data_app_crash (text, 20 bytes)\n")
		shell["dumpsys dropbox --print "+stamp+" data_app_crash"] = dropboxPrint(stamp, "data_app_crash", "body")
	}
	shell["dumpsys dropbox"] = scenarioShell{Out: listing.String()}
	c := runningCollector(t, dropboxAdb(t, shell))
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(c.stage, "crash", "android", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "# 上限 2 条 / 2.0 MB：另有 3 条没取") {
		t.Errorf("file does not say what was dropped:\n%s", b)
	}
	if n := strings.Count(string(b), "data_app_crash (text"); n != 2 {
		t.Errorf("%d entries stored, want 2:\n%s", n, b)
	}
	live, err := os.ReadFile(filepath.Join(c.stage, "live", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(live), "# 找到 5 条，取回 2 条，没取回 3 条") ||
		!strings.Contains(string(live), "# 另有 3 条超过上限或没来得及") {
		t.Errorf("live counts do not say what was dropped:\n%s", live)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "  dropbox：部分取回，已存 2 条，另有 3 条没取回（超过上限）") {
		t.Errorf("summary:\n%s", out)
	}
}

func TestDropboxSizeTruncation(t *testing.T) {
	setDropboxLimits(t, 2048, dropboxMaxEntries, dropboxTimeout)
	stamp := "2026-01-10 08:00:00"
	big := strings.Repeat("x", 5000)
	shell := map[string]scenarioShell{
		"dumpsys dropbox":           {Out: stamp + " data_app_crash (text, 5000 bytes)\n"},
		"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"},
		"dumpsys dropbox --print " + stamp + " data_app_crash": dropboxPrint(stamp, "data_app_crash", big),
	}
	c := runningCollector(t, dropboxAdb(t, shell))
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(c.stage, "crash", "android", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(b)) > 2048 {
		t.Errorf("dropbox file is %d bytes, over the 2048 limit", len(b))
	}
	if !strings.Contains(string(b), "字节没存（超过单台") {
		t.Errorf("file does not say how much was cut:\n%s", b)
	}
}

func TestDropboxTimeout(t *testing.T) {
	setDropboxLimits(t, dropboxMaxBytes, dropboxMaxEntries, 100*time.Millisecond)
	shell := map[string]scenarioShell{"dumpsys dropbox": {Hang: true}}
	c := runningCollector(t, dropboxAdb(t, shell))
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "  dropbox：超时（30 秒），已放弃") {
		t.Errorf("summary:\n%s", out)
	}
	for _, p := range []string{
		filepath.Join(c.stage, "live", "mas_1-dropbox.txt"),
		filepath.Join(c.stage, "crash", "android", "mas_1-dropbox.txt"),
	} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("a timed-out dropbox left %s: %v", p, err)
		}
	}
}

// Two listing entries of the same second and tag are one print, which returns both records: one request, two
// records counted.
func TestDropboxSameSecondSameTag(t *testing.T) {
	stamp := "2026-01-10 08:00:00"
	print := "========================================\n" + stamp + " data_app_crash (text, 10 bytes)\nfirst body\n" +
		"========================================\n" + stamp + " data_app_crash (text, 11 bytes)\nsecond body\n"
	shell := map[string]scenarioShell{
		"dumpsys dropbox":           {Out: stamp + " data_app_crash (text, 10 bytes)\n" + stamp + " data_app_crash (text, 11 bytes)\n"},
		"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"},
		"dumpsys dropbox --print " + stamp + " data_app_crash": {Out: print},
	}
	adb := dropboxAdb(t, shell)
	c := runningCollector(t, adb)
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	prints := 0
	for _, r := range reqs {
		if strings.Contains(r, "dumpsys dropbox --print") {
			prints++
		}
	}
	if prints != 1 {
		t.Errorf("%d prints for one second and tag, want 1: %q", prints, reqs)
	}
	b, err := os.ReadFile(filepath.Join(c.stage, "crash", "android", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "first body") || !strings.Contains(string(b), "second body") {
		t.Errorf("not both records stored:\n%s", b)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "  dropbox：采到 2 条（data_app_crash 2）") {
		t.Errorf("summary:\n%s", out)
	}
}

// One print of the same second and tag can return more records than the entry budget still allows (39 taken, a
// group of 2): only the records that fit are written, the rest counts as truncated.
func TestDropboxSameSecondCappedByEntries(t *testing.T) {
	setDropboxLimits(t, dropboxMaxBytes, 1, dropboxTimeout)
	stamp := "2026-01-10 08:00:00"
	print := "========================================\n" + stamp + " data_app_crash (text, 10 bytes)\nfirst body\n" +
		"========================================\n" + stamp + " data_app_crash (text, 11 bytes)\nsecond body\n"
	shell := map[string]scenarioShell{
		"dumpsys dropbox":           {Out: stamp + " data_app_crash (text, 10 bytes)\n" + stamp + " data_app_crash (text, 11 bytes)\n"},
		"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"},
		"dumpsys dropbox --print " + stamp + " data_app_crash": {Out: print},
	}
	c := runningCollector(t, dropboxAdb(t, shell))
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(c.stage, "crash", "android", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "first body") || strings.Contains(string(b), "second body") {
		t.Errorf("want only the first record stored:\n%s", b)
	}
	live, err := os.ReadFile(filepath.Join(c.stage, "live", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# 找到 2 条，取回 1 条，没取回 1 条", "# 另有 1 条超过上限或没来得及"} {
		if !strings.Contains(string(live), want) {
			t.Errorf("live counts miss %q:\n%s", want, live)
		}
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "  dropbox：部分取回，已存 1 条，另有 1 条没取回（超过上限）") {
		t.Errorf("summary:\n%s", out)
	}
}

// A returned record whose category is not one this request asked for is not counted or named publicly: the
// counts keep only the fixed categories, and the name goes to the private error file.
func TestDropboxUnknownTagStaysPrivate(t *testing.T) {
	const secret = "SECRET-DROPBOX-TAG-MARKER"
	stamp := "2026-01-10 08:00:00"
	print := "========================================\n" + stamp + " data_app_crash (text, 10 bytes)\ncrash body\n" +
		"========================================\n" + stamp + " " + secret + " (text, 11 bytes)\nsecret body\n"
	shell := map[string]scenarioShell{
		"dumpsys dropbox":           {Out: stamp + " data_app_crash (text, 10 bytes)\n"},
		"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"},
		"dumpsys dropbox --print " + stamp + " data_app_crash": {Out: print},
	}
	c := runningCollector(t, dropboxAdb(t, shell))
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	live, err := os.ReadFile(filepath.Join(c.stage, "live", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(live), secret) {
		t.Errorf("live counts name an unrequested category:\n%s", live)
	}
	if !strings.Contains(string(live), "# 按类别：data_app_crash 1") {
		t.Errorf("live counts miss the requested category:\n%s", live)
	}
	summary := strings.Join(c.lines, "\n")
	if strings.Contains(summary, secret) {
		t.Errorf("summary names an unrequested category:\n%s", summary)
	}
	errs, err := os.ReadFile(filepath.Join(c.stage, "crash", "android", "mas_1-dropbox-errors.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{secret, "有 1 条类别不符的记录"} {
		if !strings.Contains(string(errs), want) {
			t.Errorf("private error file misses %q:\n%s", want, errs)
		}
	}
}

// A record found in the listing whose first body read times out is "found but not read back", not "no records".
func TestDropboxFirstBodyUnreadable(t *testing.T) {
	setDropboxLimits(t, dropboxMaxBytes, dropboxMaxEntries, 100*time.Millisecond)
	stamp := "2026-01-10 08:00:00"
	shell := map[string]scenarioShell{
		"dumpsys dropbox":           {Out: stamp + " data_app_crash (text, 10 bytes)\n"},
		"date '+%Y-%m-%d %H:%M:%S'": {Out: "2026-01-10 09:00:00\n"},
		"dumpsys dropbox --print " + stamp + " data_app_crash": {Hang: true},
	}
	c := runningCollector(t, dropboxAdb(t, shell))
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(c.lines, "\n")
	if !strings.Contains(out, "  dropbox：找到了 1 条，但一条也没取回（超时）") {
		t.Errorf("summary:\n%s", out)
	}
	if strings.Contains(out, "没有崩溃或无响应记录") {
		t.Errorf("a failed read was reported as no records:\n%s", out)
	}
	live, err := os.ReadFile(filepath.Join(c.stage, "live", "mas_1-dropbox.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(live), "# 没取回："+stamp+" data_app_crash（超时）") {
		t.Errorf("live counts do not name the unread record:\n%s", live)
	}
}

func TestDropboxAdbFailureIsOneLine(t *testing.T) {
	adb := startFakeAdb(t, scenarioAdb{}) // no device at all
	guardDials(t, adb.port())
	c := runningCollector(t, adb)
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range c.lines {
		if strings.Contains(l, "dropbox") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "读取失败") {
		t.Errorf("dropbox lines = %q", lines)
	}
}
