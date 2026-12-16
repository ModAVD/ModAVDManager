package report

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/diagnostics"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// A fresh live logcat shares the budget of the logs copied from logs\: when the pool is already at the cap, the
// oldest copies are evicted for the snapshot, so the package keeps the new record and the pool stays within the
// budget. The ordinary pool and a diagnostic instance's pool both.
func TestLiveLogcatSharesLogBudget(t *testing.T) {
	for _, tc := range []struct {
		name string
		diag bool
	}{
		{"shared budget", false},
		{"diagnostic budget", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adb := startFakeAdb(t, liveAdbData("emulator-20010\tdevice\n", "emulator-20010"))
			guardDials(t, adb.port())
			la, r := testutil.TempDir(t), testutil.TempDir(t)
			logDir := filepath.Join(r, root.LogsDir)
			if err := os.MkdirAll(logDir, 0o755); err != nil {
				t.Fatal(err)
			}
			saved, savedDiag := logCapBytes, diagnosticLogCapBytes
			t.Cleanup(func() { logCapBytes, diagnosticLogCapBytes = saved, savedDiag })
			logCapBytes, diagnosticLogCapBytes = 100, 100
			// 120 bytes of old logs: the copy keeps the newest 80
			for _, stamp := range []string{"20261129-100000", "20261129-110000", "20261129-120000"} {
				if err := os.WriteFile(filepath.Join(logDir, "mas_1-"+stamp+".log"), bytes.Repeat([]byte("o"), 40), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			c := liveOwnershipCollectorAt(t, adb, []Process{
				{PID: 7901, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
			}, []string{"mas_1"}, map[string]string{"LOCALAPPDATA": la}, r)
			if tc.diag {
				c.diagnostics = map[int]diagnostics.State{1: {Enabled: true}}
			}
			writeRegistration(t, la, 7901, filepath.Join(c.root, root.AvdDir, "mas_1.avd"), 20010)
			if err := c.runningAndAdb(); err != nil {
				t.Fatal(err)
			}
			if err := c.emulatorLogs(); err != nil {
				t.Fatal(err)
			}
			raw := strings.Repeat("l", 50)
			s := adb.data.Serials["emulator-20010"]
			s.Shell = map[string]scenarioShell{
				"export ANDROID_LOG_TAGS=''; exec logcat '-d' '-v' 'threadtime' '-b' 'main,system,crash,events'": {Out: raw},
			}
			adb.data.Serials["emulator-20010"] = s
			c.captureLiveLogcats()
			var live string
			for _, lf := range c.stagedLogcats {
				if strings.HasSuffix(lf.path, "-live.txt") {
					live = lf.path
				}
			}
			if live == "" {
				t.Fatalf("the live snapshot was not staged:\n%s", strings.Join(c.lines, "\n"))
			}
			if b, err := os.ReadFile(live); err != nil || string(b) != raw {
				t.Fatalf("live snapshot = %q, %v", b, err)
			}
			files, err := listFiles(filepath.Join(c.stage, root.LogsDir))
			if err != nil {
				t.Fatal(err)
			}
			var total int64
			for _, f := range files {
				total += f.Size()
			}
			if total > 100 {
				t.Errorf("staged logs = %d bytes, over the 100-byte budget", total)
			}
			if total != 90 {
				t.Errorf("staged logs = %d bytes, want 40 copied + 50 live", total)
			}
			if len(files) != 2 {
				t.Errorf("%d staged files, want one old copy and the live snapshot", len(files))
			}
			if !strings.Contains(strings.Join(c.lines, "\n"), "为现场 logcat 丢掉了最旧的 1 份") {
				t.Errorf("the summary does not say what was dropped:\n%s", strings.Join(c.lines, "\n"))
			}
		})
	}
}
