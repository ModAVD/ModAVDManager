package report

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

const reportTestBoot = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
const reportTestStale = "11111111-2222-3333-4444-555555555555"

func nextReportFixture(evidence string) string {
	return "next-services-v1\nboot " + reportTestBoot + "\n" + evidence + "end " + reportTestBoot + "\n"
}

func TestNextServiceSummaryRedactsAndDistinguishesStale(t *testing.T) {
	s, ok := readNextServiceSnapshot(nextReportFixture("proxy " + reportTestBoot + ":ready 1760000000\n" +
		"cleanup " + reportTestStale + ":failed 1760000000\nwriter-proxy 126 permission\n" +
		"proxy-dir present\nproxy-pid 1079\nproxy-state present\nproxy-state-running true\n" +
		"proxy-state-rules ok\nproxy-log present\nproxy-event redacted\nproxy-event reloaded\n" +
		"proxy-event socks5://sentinel:user@192.0.2.1\nsecret token-value\n"))
	if !ok || !strings.Contains(s.field("proxy"), "matches_boot=yes") ||
		!strings.Contains(s.field("cleanup"), "matches_boot=no") || !strings.Contains(s.field("proxy"), "modified_utc=2025-") ||
		s.field("writer-proxy") != "exit=126; stderr=permission" {
		t.Fatalf("parsed snapshot %+v", s)
	}
	if p := s.proxySummary(); !strings.Contains(p, "proxy.pid=1079") ||
		!strings.Contains(p, "recent_event_kinds=redacted,reloaded") || !strings.Contains(p, "proxy.egress=unknown") ||
		strings.Contains(p, "sentinel") || strings.Contains(p, "192.0.2.1") || strings.Contains(p, "token-value") {
		t.Fatalf("proxy summary %q", p)
	}
}

func TestNextServiceSummaryMissingAndInterrupted(t *testing.T) {
	s, ok := readNextServiceSnapshot(nextReportFixture("proxy missing -\nproxy-dir missing\n"))
	if !ok || !strings.Contains(s.field("proxy"), "missing") || s.field("writer-proxy") != "unknown" ||
		s.field("proxy-pid") != "unknown" {
		t.Fatalf("old or incomplete module: %+v", s)
	}
	for _, data := range []string{
		"", "not supported\n", "next-services-v1\nboot incompatible\nend incompatible\n",
		strings.Replace(nextReportFixture(""), "end "+reportTestBoot, "end "+reportTestStale, 1),
		nextReportFixture(strings.Repeat("x", nextServicesLimit)),
	} {
		if _, ok := readNextServiceSnapshot(data); ok {
			t.Fatalf("unexpectedly parsed incompatible output")
		}
	}
}

func TestNextServiceReportUsesRegisteredGuestAndNeverClassicFiles(t *testing.T) {
	needNextEngine(t)
	for _, tc := range []struct {
		name     string
		play     bool
		output   scenarioShell
		wantNext bool
	}{
		{"current", true, scenarioShell{Out: nextReportFixture("proxy " + reportTestBoot + ":ready 1760000000\n" +
			"cleanup " + reportTestStale + ":ready 1760000000\nproxy-dir present\nproxy-pid 73\nproxy-state present\n" +
			"proxy-log present\nproxy-event started\n")}, true},
		{"no-root-or-old-module", true, scenarioShell{Out: "unsupported\n"}, false},
		{"old-image", false, scenarioShell{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const serial = "emulator-20070"
			d := liveAdbData(serial+"\tdevice\n", serial)
			d.Serials[serial].Shell["su 0 sh -c "+shellQuote(nextServicesProbe)] = tc.output
			a := startFakeAdb(t, d)
			guardDials(t, a.port())
			c := liveOwnershipCollector(t, a, []Process{
				{PID: 8101, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: nextQemuCommand("E:\\r")},
			}, []string{"mas_7"}, map[string]string{"LOCALAPPDATA": testutil.TempDir(t)})
			c.engines[7] = engine.Next
			c.nextPlay = map[int]bool{7: tc.play}
			writeRegistrationIn(t, nextRegistrationDir(c), 8101, filepath.Join(c.root, root.AvdDir, "mas_7.avd"), 20070)
			if err := os.WriteFile(filepath.Join(c.root, root.MetadataFile), []byte(`{"instances":{"7":{"appProxy":{}}}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := c.runningAndAdb(); err != nil {
				t.Fatal(err)
			}
			if err := c.live(); err != nil {
				t.Fatal(err)
			}
			appPath := filepath.Join(c.stage, "live", "mas_7-app-proxy.txt")
			text, err := os.ReadFile(appPath)
			wantSpecialist := nextServicesFallback
			if tc.wantNext {
				wantSpecialist = "proxy.pid=73"
			}
			if err != nil || !strings.Contains(string(text), wantSpecialist) {
				t.Fatalf("missing nonempty specialist output: %q %v", text, err)
			}
			path := filepath.Join(c.stage, "live", "mas_7-next-services.txt")
			text, err = os.ReadFile(path)
			if tc.wantNext && (err != nil || !strings.Contains(string(text), "matches_boot=no") ||
				!strings.Contains(string(text), "proxy.pid=73")) {
				t.Fatalf("bad Next report: %q %v", text, err)
			}
			if !tc.wantNext && !os.IsNotExist(err) {
				t.Fatalf("unexpected Next report: %q %v", text, err)
			}
			_, req := a.seen()
			for _, r := range req {
				if strings.Contains(r, "/data/local/tmp/modavd-proxy") {
					t.Fatalf("Next requested Classic proxy files: %q", r)
				}
			}
		})
	}
}

func TestNextServiceGuestProbeRedactsBeforeADB(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "modavd", "proxy"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, val := range map[string]string{
		"boot-id":                    reportTestBoot + "\n",
		"service-proxy.ready":        reportTestBoot + ":ready\n",
		"service-cleanup.ready":      reportTestStale + ":failed\n",
		"service-proxy.log-result":   reportTestBoot + ":126:permission\n",
		"service-cleanup.log-result": reportTestStale + ":1:other\n",
		"proxy/state.json":           "{\n  \"running\": true,\n  \"server\": {\"url\": \"socks5://secret-user:secret-pass@192.0.2.1\"},\n  \"rules\": \"partial\",\n  \"counters\": {\"bytes\": 34108}\n}\n",
		"proxy/proxyd.log":           strings.Repeat("old secret-pass\n", 900) + "2026/12/17 启动（modavd-proxyd）：socks5://secret-user:secret-pass@192.0.2.1\n2026/12/17 observed-connection 198.51.100.2\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, "modavd", name), []byte(val), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.Replace(nextServicesProbe, "cd /data/adb/modules", "fixture=$PWD/modavd", 1)
	script = strings.ReplaceAll(script, "/proc/sys/kernel/random/boot_id", "\"$fixture/boot-id\"")
	cmd := exec.Command(sh, "-c", script)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("synthetic guest probe failed: %v", err)
	}
	m, ok := readNextServiceSnapshot(string(out))
	if !ok || m.field("writer-proxy") != "exit=126; stderr=permission" ||
		m.field("writer-cleanup") != "unknown" || m.field("proxy-state-rules") != "partial" ||
		!strings.Contains(m.field("cleanup"), "matches_boot=no") || strings.Join(m.events, ",") !=
		"redacted,redacted,redacted,redacted,redacted,redacted,redacted,redacted,redacted,redacted,started,redacted" {
		t.Fatalf("unexpected synthetic probe result: parsed=%t; candidate=%+v", ok, m)
	}
	for _, secret := range []string{"secret-pass", "secret-user", "192.0.2.1", "198.51.100.2", "34108", "observed-connection"} {
		if strings.Contains(string(out), secret) {
			t.Fatal("unsanitized output before ADB")
		}
	}
}
