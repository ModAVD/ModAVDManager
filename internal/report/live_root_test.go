package report

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A root probe that times out is not a refusal: the command's own failure stays in the summary, and the rest of
// the report goes on.
func TestRootProbeTimeoutKeepsCommandFailure(t *testing.T) {
	shell := map[string]scenarioShell{
		"su 0 dmesg || dmesg": {Err: "dmesg: klogctl: Operation not permitted\n", Exit: intp(1)},
		"su 0 id -u":          {Hang: true},
	}
	adb := dropboxAdb(t, shell)
	c := runningCollector(t, adb)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	c.ctx = ctx
	liveDir := filepath.Join(c.stage, "live")
	if err := os.MkdirAll(liveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := c.liveCommand(liveDir, "mas_1", "emulator-20010", "dmesg", "shell", []string{"su 0 dmesg || dmesg"}, true); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(c.lines, "\n")
	if strings.Contains(out, "没有 root") {
		t.Errorf("a timed-out probe was reported as no root:\n%s", out)
	}
	if !strings.Contains(out, "dmesg：退出码 1") {
		t.Errorf("the command's own failure is gone:\n%s", out)
	}
}
