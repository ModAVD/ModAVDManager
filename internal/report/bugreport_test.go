package report

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// setBugReportTimeout lowers the bug report limit for one test.
func setBugReportTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := bugReportTimeout
	bugReportTimeout = d
	t.Cleanup(func() { bugReportTimeout = old })
}

func TestBugReportNotTakenByDefault(t *testing.T) {
	adb := dropboxAdb(t, map[string]scenarioShell{})
	c := runningCollector(t, adb)
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	_, reqs := adb.seen()
	for _, r := range reqs {
		if strings.Contains(r, "bugreport") {
			t.Errorf("bugreport taken without the option: %q", r)
		}
	}
	if _, err := os.Stat(filepath.Join(c.stage, "live", "mas_1-bugreport.zip")); !os.IsNotExist(err) {
		t.Errorf("bugreport file without the option: %v", err)
	}
}

// --bugreport: bugreportz makes the zip on the device, then it is read back; plain shell, no su.
func TestBugReportTakesZip(t *testing.T) {
	payload := append([]byte("PK\x03\x04"), []byte("zip body")...)
	exec := map[string]struct{ B64 string }{"cat '/data/local/tmp/br.zip'": {B64: base64.StdEncoding.EncodeToString(payload)}}
	shell := map[string]scenarioShell{
		"bugreportz -p": {Out: "BEGIN:/data/local/tmp/br.zip\nPROGRESS:1/1\nOK:/data/local/tmp/br.zip\n"},
	}
	adb := adbWith(t, shell, exec)
	c := runningCollector(t, adb)
	c.opt.BugReport = true
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(c.stage, "live", "mas_1-bugreport.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(payload) {
		t.Errorf("bugreport file = %q, want %q", b, payload)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "  bugreport：") || strings.Contains(out, "超时") {
		t.Errorf("summary:\n%s", out)
	}
	_, reqs := adb.seen()
	pulled := false
	for _, r := range reqs {
		if r == "emulator-20010 exec:cat '/data/local/tmp/br.zip'" {
			pulled = true
		}
		if (strings.Contains(r, "bugreport") || strings.Contains(r, "br.zip")) && strings.Contains(r, "su ") {
			t.Errorf("bugreport used su: %q", r)
		}
	}
	if !pulled {
		t.Errorf("the device's zip was not read back: %q", reqs)
	}
}

func TestBugReportTimeout(t *testing.T) {
	setBugReportTimeout(t, 100*time.Millisecond)
	adb := dropboxAdb(t, map[string]scenarioShell{"bugreportz -p": {Hang: true}})
	c := runningCollector(t, adb)
	c.opt.BugReport = true
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "  bugreport：超时（5 分钟），已放弃") {
		t.Errorf("summary:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(c.stage, "live", "mas_1-bugreport.zip")); !os.IsNotExist(err) {
		t.Errorf("a timed-out bugreport left a file: %v", err)
	}
}

func TestBugReportDeviceWithoutZip(t *testing.T) {
	adb := dropboxAdb(t, map[string]scenarioShell{"bugreportz -p": {Out: "FAIL:not enough space\n", Exit: intp(1)}})
	c := runningCollector(t, adb)
	c.opt.BugReport = true
	if err := c.live(); err != nil {
		t.Fatal(err)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "  bugreport：设备没有生成报告（退出码 1") {
		t.Errorf("summary:\n%s", out)
	}
}

func intp(n int) *int { return &n }
