package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBootTimingReportSelection(t *testing.T) {
	dir, stage := t.TempDir(), t.TempDir()
	for _, name := range []string{"mas_3-boot-timing.log", "mas_3-boot-timing.log.1", "mas_4-boot-timing.log",
		"mas_3-boot-timing.log.2", "mas_3-other.log", ".mas_3-boot-timing.log.lock"} {
		putDiagnosticFile(t, filepath.Join(dir, name), "boot timing\n")
	}
	putDiagnosticFile(t, filepath.Join(dir, "mas_5-boot-timing.log"), strings.Repeat("x", (256<<10)+1))
	c := &collector{ctx: t.Context(), stage: stage, opt: CollectOptions{Instances: []int{3, 5}}}
	c.bootTimingLogs(dir, mustShutdownTimingFiles(t, dir))
	entries, err := os.ReadDir(filepath.Join(stage, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Name() != "mas_3-boot-timing.log" || entries[1].Name() != "mas_3-boot-timing.log.1" {
		t.Fatalf("unexpected report files %v", entries)
	}
}
