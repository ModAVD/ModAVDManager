package report

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/appproxy"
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
		name          string
		play          bool
		output        scenarioShell
		wantNext      bool
		unknownEngine bool
	}{
		{"current", true, scenarioShell{Out: nextReportFixture("proxy " + reportTestBoot + ":ready 1760000000\n" +
			"cleanup " + reportTestStale + ":ready 1760000000\nproxy-dir present\nproxy-pid 73\nproxy-state present\n" +
			"proxy-log present\nproxy-event started\n")}, true, false},
		{"no-root-or-old-module", true, scenarioShell{Out: "unsupported\n"}, false, false},
		{"old-image", false, scenarioShell{}, false, false},
		{"unknown-engine", false, scenarioShell{}, false, true},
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
			if tc.unknownEngine {
				// The registration is already bound to the owned process; make just the
				// engine metadata unreadable as a separate report-routing scenario.
				c.engines[7] = engine.Unknown
			}
			if err := c.live(); err != nil {
				t.Fatal(err)
			}
			appPath := filepath.Join(c.stage, "live", "mas_7-app-proxy.txt")
			text, err := os.ReadFile(appPath)
			wantSpecialist := nextServicesFallback
			if !tc.play {
				wantSpecialist = nextServicesNonPlay
			}
			if tc.wantNext {
				wantSpecialist = "proxy.pid=73"
			}
			if tc.unknownEngine {
				if !os.IsNotExist(err) || !strings.Contains(strings.Join(c.lines, "\n"), "无法识别实例引擎") {
					t.Fatalf("Unknown engine: expected only an explanatory summary; err=%v", err)
				}
			} else if err != nil || !strings.Contains(string(text), wantSpecialist) {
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
		"proxy/proxyd.lock":          "555",
		"proxy/proxyd.log": strings.Repeat("old secret-pass\n", 900) +
			"2026/12/17 启动（modavd-proxyd）：socks5://secret-user:secret-pass@192.0.2.1\n2026/12/17 规则少了（partial），补上\n2026/12/17 observed-connection 198.51.100.2\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, "modavd", name), []byte(val), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.Replace(nextServicesProbe, "cd /data/adb/modules",
		"fixture=$PWD/modavd\n"+
			"readlink() { [ \"$1\" = /proc/555/exe ] && printf '/system/bin/unrelated-fixture\\n'; }\n"+
			"stat() { case \"$2\" in %s) count=$(wc -c < \"$3\") && printf '%s\\n' \"$((count))\" ;; %Y) echo 1760000000 ;; *) return 1 ;; esac; }", 1)
	script = strings.ReplaceAll(script, "/proc/sys/kernel/random/boot_id", "\"$fixture/boot-id\"")

	state := appproxy.Status{Running: true, Rules: appproxy.RulesPartial,
		Server:   appproxy.ServerStatus{URL: "socks5://secret-user:secret-pass@192.0.2.1"},
		Counters: appproxy.Counters{BytesUp: 34108}}
	state.Apps = []appproxy.AppStatus{{Package: "org.fixture.private"}}
	// The production writer uses exactly one space. Also exercise the compact form and
	// a full-length list that puts the actual top-level rules field beyond 4 KiB.
	pretty, err := json.MarshalIndent(state, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	compact, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	for len(state.Apps) < appproxy.MaxApps {
		state.Apps = append(state.Apps, appproxy.AppStatus{Package: fmt.Sprintf("org.fixture.private.app%d", len(state.Apps)),
			SharedWith: []string{"org.fixture.private.long.package.name.one", "org.fixture.private.long.package.name.two"}})
	}
	long, err := json.MarshalIndent(state, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Index(string(long), "\n \"rules\"") <= 4096 || len(long) > 65536 {
		t.Fatal("long fixture did not exercise the real cutoff")
	}
	for _, tc := range []struct {
		name, raw, read, running, rules string
	}{
		{"producer-indent", string(pretty), "valid", "true", "partial"},
		{"compact", string(compact), "valid", "true", "partial"},
		{"long-producer", string(long), "valid", "true", "partial"},
		{"nested-and-reordered", `{"rules":"off","nested":{"running":true,"rules":"failed","secret":"\\\"x"},"running":false}`, "valid", "false", "off"},
		{"escaped-keys", `{"r\u0075les":"o\u006b","\u0072unning":true}`, "valid", "true", "ok"},
		{"old-unsupported-values", `{"running":"true","rules":"legacy"}`, "valid", "unknown", "unknown"},
		{"invalid", `{"running":true,"rules":"partial",`, "invalid", "unknown", "unknown"},
		{"duplicate", `{"running":true,"running":false,"rules":"partial"}`, "invalid", "unknown", "unknown"},
		{"at-cap", string(compact) + strings.Repeat(" ", 65536-len(compact)), "valid", "true", "partial"},
		{"oversized", string(compact) + strings.Repeat(" ", 65537-len(compact)), "oversized", "unknown", "unknown"},
		{"invalid-delimiter", string(compact) + "\x01", "invalid", "unknown", "unknown"},
		{"too-deep", `{"nested":` + strings.Repeat("[", 40) + "0" + strings.Repeat("]", 40) + "}", "invalid", "unknown", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "modavd", "proxy", "state.json"), []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(sh, "-c", script)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("synthetic guest probe failed: %v", err)
			}
			m, ok := readNextServiceSnapshot(string(out))
			if !ok || m.field("writer-proxy") != "exit=126; stderr=permission" ||
				m.field("writer-cleanup") != "unknown" || !strings.Contains(m.field("cleanup"), "matches_boot=no") ||
				m.field("proxy-pid") != "unverified" ||
				m.field("proxy-state-read") != tc.read || m.field("proxy-state-running") != tc.running ||
				m.field("proxy-state-rules") != tc.rules || !strings.HasSuffix(strings.Join(m.events, ","), "started,rules-missing,redacted") {
				t.Fatalf("unexpected synthetic probe result: parsed=%t; candidate=%+v", ok, m)
			}
			for _, secret := range []string{"secret-pass", "secret-user", "192.0.2.1", "198.51.100.2", "34108",
				"observed-connection", "org.fixture.private", "/system/bin/unrelated-fixture"} {
				if strings.Contains(string(out), secret) {
					t.Fatal("unsanitized output before ADB")
				}
			}
		})
	}
}
