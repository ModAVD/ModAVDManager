package report

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"modavd/internal/root"
)

func writeSized(t *testing.T, path string, n int, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", n)), 0o600); err != nil {
		t.Fatal(err)
	}
	if !mod.IsZero() {
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
}

// TestEstimateSizes: each instance's own logs and failed boots by the collector's rules (the newest 8 emulator
// logs), the manager logs' tails and the recent ModAVD crash dumps as shared; only the temporary root and
// environment are read.
func TestEstimateSizes(t *testing.T) {
	base := t.TempDir()
	r := &root.Root{Dir: filepath.Join(base, "root")}
	logs := filepath.Join(r.Dir, root.LogsDir)
	now := time.Date(2026, 1, 14, 12, 0, 0, 0, time.Local)
	for d := 1; d <= 10; d++ { // ten boots of mas_1: the newest eight count
		writeSized(t, filepath.Join(logs, "mas_1-202601"+pad2(d)+"-090000.log"), 100*d, time.Time{})
	}
	writeSized(t, filepath.Join(logs, "logcat-mas_1-20260110-090000.txt"), 1000, time.Time{})
	writeSized(t, filepath.Join(logs, "modavd-bridge-1-20260110-090000.log"), 7, time.Time{})
	writeSized(t, filepath.Join(logs, "mas_1-20260110-090000-bootfail", "focus.txt"), 50, time.Time{})
	writeSized(t, filepath.Join(logs, "mas_2-20260110-090000.log"), 30, time.Time{})
	writeSized(t, filepath.Join(logs, "modavd-ui.log"), 400, time.Time{})
	writeSized(t, filepath.Join(logs, "fetch-components.log"), 20, time.Time{})
	writeSized(t, filepath.Join(logs, "unrelated.txt"), 9999, time.Time{})

	local := filepath.Join(base, "local")
	dbs := filepath.Join(local, "Temp", "AndroidEmulator")
	writeSized(t, filepath.Join(dbs, "emu-crash-37.2.10-mas.db", "reports", "new.dmp"), 3000, now.Add(-time.Hour))
	writeSized(t, filepath.Join(dbs, "emu-crash-37.2.10-mas.db", "reports", "old.dmp"), 5000, now.AddDate(0, 0, -8))
	writeSized(t, filepath.Join(dbs, "emu-crash-37.2.10.db", "reports", "official.dmp"), 7000, now.Add(-time.Hour))

	oldEnv, oldNow := estimateEnv, estimateNow
	t.Cleanup(func() { estimateEnv, estimateNow = oldEnv, oldNow })
	estimateEnv = func(k string) string {
		switch k {
		case "LOCALAPPDATA":
			return local
		case "TEMP":
			return filepath.Join(local, "Temp")
		}
		return ""
	}
	estimateNow = func() time.Time { return now }

	est := EstimateSizes(r)
	// boots 3..10: 300+...+1000 = 5200; logcat 1000, bridge 7, boot folder 50
	if got, want := est.Instances[1], int64(5200+1000+7+50); got != want {
		t.Errorf("mas_1 = %d, want %d", got, want)
	}
	if got := est.Instances[2]; got != 30 {
		t.Errorf("mas_2 = %d, want 30", got)
	}
	if len(est.Instances) != 2 {
		t.Errorf("instances: %v", est.Instances)
	}
	shared := int64(400 + 20)
	if runtime.GOOS == "windows" {
		shared += 3000 // the recent ModAVD dump only
	}
	if est.Shared != shared {
		t.Errorf("shared = %d, want %d", est.Shared, shared)
	}
}

func pad2(d int) string {
	if d < 10 {
		return "0" + string(rune('0'+d))
	}
	return "10"
}
