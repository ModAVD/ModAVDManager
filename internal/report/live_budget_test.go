package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/diagnostics"
	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// A live snapshot must not invalidate the earlier summary or evict a copied log, in either pool.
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
			// The initial 120 bytes are trimmed to 80 by emulatorLogs. The later live capture
			// must not drop either of the two files declared in its summary.
			if err := os.WriteFile(filepath.Join(logDir, "logcat-mas_1-20261129-100000.txt"), []byte(strings.Repeat("o", 40)), 0o644); err != nil {
				t.Fatal(err)
			}
			const denied = "WHPX: Failed to setup partition, hr=80070005\n"
			const boot = "mas_1-20261129-110000.log"
			copied := map[string]string{
				boot:                               denied,
				"logcat-mas_1-20261129-120000.txt": strings.Repeat("o", 80-len(denied)),
			}
			for file, contents := range copied {
				if err := os.WriteFile(filepath.Join(logDir, file), []byte(contents), 0o644); err != nil {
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
			raw := strings.Repeat("l", 20) + strings.Repeat("x", 30)
			s := adb.data.Serials["emulator-20010"]
			s.Shell = map[string]scenarioShell{
				"export ANDROID_LOG_TAGS=''; exec logcat '-d' '-v' 'threadtime' '-b' 'main,system,crash,events'": {Out: raw},
			}
			adb.data.Serials["emulator-20010"] = s
			// A Classic permit and its saved log do not justify another live read.
			beforeClassic, _ := adb.seen()
			c.captureLiveLogcats()
			if after, _ := adb.seen(); after != beforeClassic || len(c.stagedLogcats) != 1 {
				t.Fatalf("Classic logcat should use the existing host copy: %+v", c.stagedLogcats)
			}
			c.engines[1] = engine.Next
			c.captureLiveLogcats()
			if len(c.stagedLogcats) != 2 || !c.stagedLogcats[1].truncated {
				t.Fatalf("want copied logcat and clipped snapshot, got %+v\n%s", c.stagedLogcats, strings.Join(c.lines, "\n"))
			}
			live := c.stagedLogcats[1].path
			if b, err := os.ReadFile(live); err != nil || string(b) != raw[:20] {
				t.Fatalf("live snapshot = %q, %v; want only the 20 bytes left", b, err)
			}
			for file, want := range copied {
				if b, err := os.ReadFile(filepath.Join(c.stage, root.LogsDir, file)); err != nil || string(b) != want {
					t.Errorf("staged %s = %q, %v; want unchanged copy", file, b, err)
				}
			}
			summary := strings.Join(c.lines, "\n")
			if !strings.Contains(summary, "共复制 2 份") || !strings.Contains(summary, boot) || !strings.Contains(summary, "20 字节，日志预算只留得下这么多") {
				t.Errorf("summary does not describe the staged files:\n%s", summary)
			}
			before, _ := adb.seen()
			c.captureLiveLogcats()
			if after, _ := adb.seen(); after != before || len(c.stagedLogcats) != 2 || !strings.Contains(strings.Join(c.lines, "\n"), "日志预算已满") {
				t.Errorf("a full pool should skip capture without another read:\n%s", strings.Join(c.lines, "\n"))
			}
		})
	}
}

func TestLiveLogcatSharedBudgetAcrossInstances(t *testing.T) {
	saved := logCapBytes
	t.Cleanup(func() { logCapBytes = saved })
	logCapBytes = 10
	c := &collector{stage: testutil.TempDir(t), diagnostics: map[int]diagnostics.State{4: {Enabled: true}}}
	for _, tc := range []struct{ instance, data, want string }{
		{"mas_1", "abcdef", "abcdef"},
		{"mas_2", "ghijkl", "ghij"},
		{"mas_3", "no room", ""},
		{"mas_4", "separate", "separate"},
	} {
		file := "logcat-" + tc.instance + "-20261129-120000-live.txt"
		p, n, err := c.stageLiveLogcat(tc.instance, file, []byte(tc.data))
		if err != nil || n != int64(len(tc.want)) {
			t.Fatalf("%s: staged %d bytes, %v; want %d", tc.instance, n, err, len(tc.want))
		}
		if tc.want == "" {
			if _, err := os.Stat(filepath.Join(c.stage, root.LogsDir, file)); p != "" || !os.IsNotExist(err) {
				t.Fatalf("full pool left a file: %q, stat: %v", p, err)
			}
			continue
		}
		if b, err := os.ReadFile(p); err != nil || string(b) != tc.want {
			t.Fatalf("%s: got %q, %v; want %q", tc.instance, b, err, tc.want)
		}
	}
	if c.sharedLogBytes != 10 || c.diagnosticBytes[4] != 8 {
		t.Fatalf("shared=%d, diagnostic=%v", c.sharedLogBytes, c.diagnosticBytes)
	}
}

func TestLiveLogcatWriteConflictPreservesBudget(t *testing.T) {
	c := &collector{stage: testutil.TempDir(t)}
	const file = "logcat-mas_1-20261129-120000-live.txt"
	p, n, err := c.stageLiveLogcat("mas_1", file, []byte("first"))
	if err != nil || n != 5 {
		t.Fatalf("first snapshot: %d, %v", n, err)
	}
	if path, size, err := c.stageLiveLogcat("mas_1", file, []byte("replacement")); !os.IsExist(err) || path != "" || size != 0 {
		t.Fatalf("conflicting write = %q, %d, %v", path, size, err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "first" || c.sharedLogBytes != 5 {
		t.Fatalf("first snapshot = %q, %v; shared bytes = %d", b, err, c.sharedLogBytes)
	}
}
