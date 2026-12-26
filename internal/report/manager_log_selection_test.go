package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/errs"
)

func TestManagerLogKeepsErrorOutput(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "modavd-ui.log"), filepath.Join(dir, "selected.log")
	err := errs.Wrap(errs.LaunchFailed, errs.New(errs.LaunchFailed, "inner").WithOutput("raw one\nraw two"), "failed")
	// The GUI file sink indents continuation lines under a single timestamp.
	const header = "2026-01-01 12:00:00.000 [警告] "
	record := header + "[j1] 实例 3 " + strings.ReplaceAll(errs.LogText(err), "\n", "\n    ") + "\n"
	if err := os.WriteFile(src, []byte(record+header+"[j2] 实例 4 failed\n    unrelated\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c := collector{opt: CollectOptions{Instances: []int{3}}}
	if err := c.copyManagerLog(src, dst); err != nil {
		t.Fatal(err)
	}
	got, readErr := os.ReadFile(dst)
	if readErr != nil || !strings.Contains(string(got), "failed\n    raw one\n    raw two") || strings.Contains(string(got), "unrelated") {
		t.Fatalf("selected log %q, err=%v", got, readErr)
	}
}
