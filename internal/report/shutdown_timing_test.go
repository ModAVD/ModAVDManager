package report

import (
	"os"
	"path/filepath"
	"testing"
)

func TestShutdownTimingReportSelection(t *testing.T) {
	dir, stage := t.TempDir(), t.TempDir()
	for _, name := range []string{"mas_3-shutdown-timing.log", "mas_3-shutdown-timing.log.1", "mas_4-shutdown-timing.log", "mas_3-shutdown-timing.log.2", "mas_3-private.log"} {
		putDiagnosticFile(t, filepath.Join(dir, name), "shutdown timing\n")
	}
	c := &collector{ctx: t.Context(), stage: stage, opt: CollectOptions{Instances: []int{3}}}
	c.shutdownTimingLogs(dir, mustShutdownTimingFiles(t, dir))
	entries, err := os.ReadDir(filepath.Join(stage, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Name() != "mas_3-shutdown-timing.log" || entries[1].Name() != "mas_3-shutdown-timing.log.1" {
		t.Fatalf("unexpected report files %v", entries)
	}
}

func mustShutdownTimingFiles(t *testing.T, dir string) []os.FileInfo {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []os.FileInfo
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, info)
	}
	return out
}
