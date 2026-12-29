// Copyright 2026 ClozyA
package diag

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/diagnostics"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestCaptureBufferReceipt(t *testing.T) {
	r, err := (&root.Root{Dir: t.TempDir()}).WithRuntime(root.RuntimeConfig{PortBase: 28700, AdbServerPort: 28799, ScriptAdbServerPort: 28798})
	if err != nil {
		t.Fatal(err)
	}
	q := host.Process{PID: 24, Created: 9001}
	p := diagnostics.State{Enabled: true, Since: "2026-01-01T00:00:00Z"}
	b := &bufferReceipt{Index: 2, PID: q.PID, Created: q.Created, Enabled: p.Enabled, Since: p.Since}
	token, err := captureRuntimeToken(r, b)
	if err != nil {
		t.Fatal(err)
	}
	var got *bufferReceipt
	decoded, err := captureRuntimeFromToken(r, token, &got)
	if err != nil || decoded.AdbServerPort() != 28799 || !got.matches(2, q, p) {
		t.Fatalf("receipt: %+v / %v", got, err)
	}
	if got.matches(1, q, p) || got.matches(2, host.Process{PID: q.PID, Created: q.Created + 1}, p) ||
		got.matches(2, host.Process{PID: q.PID + 1, Created: q.Created}, p) ||
		got.matches(2, q, diagnostics.State{Enabled: true, Since: "changed"}) ||
		got.matches(2, q, diagnostics.State{Since: p.Since}) {
		t.Fatal("accepted unrelated capture or policy")
	}
	legacy, err := CaptureRuntimeToken(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = captureRuntimeFromToken(r, legacy, &got); err != nil || got != nil || got.matches(2, q, p) {
		t.Fatal("legacy token should configure buffers")
	}
}

func TestEffectiveDiagnosticPolicy(t *testing.T) {
	saved := ReadOperationalDiagnostics
	t.Cleanup(func() { ReadOperationalDiagnostics = saved })

	on := diagnostics.State{Enabled: true, Since: "2026-12-22T00:00:00Z", CreatedAt: "2026-12-21T00:00:00Z"}
	clamped := diagnostics.State{Enabled: false, Since: "", CreatedAt: on.CreatedAt}
	ReadOperationalDiagnostics = func(*root.Root) (map[int]diagnostics.State, error) {
		return map[int]diagnostics.State{6: on}, nil
	}

	q := host.Process{PID: 4242, Created: 1234}
	classic := &avd.Instance{Index: 6, Engine: engine.Classic}
	next := &avd.Instance{Index: 6, Engine: engine.Next}

	s := &Service{
		NextSvcsAvail:  func(*avd.Instance) bool { return true },
		ReadBootRecord: func(int) (contract.BootRecord, bool) { return contract.BootRecord{}, false },
	}
	if got, err := s.EffectiveDiagnosticPolicy(6, classic, &q); err != nil || got != on {
		t.Fatalf("classic = %+v / %v, want %+v", got, err, on)
	}
	if got, err := s.EffectiveDiagnosticPolicy(6, next, &q); err != nil || got != on {
		t.Fatalf("next rooted = %+v / %v, want %+v", got, err, on)
	}

	s.NextSvcsAvail = func(*avd.Instance) bool { return false }
	if got, err := s.EffectiveDiagnosticPolicy(6, next, &q); err != nil || got != clamped {
		t.Fatalf("next rootless = %+v / %v, want %+v", got, err, clamped)
	}

	s.NextSvcsAvail = func(*avd.Instance) bool { return true }
	s.ReadBootRecord = func(int) (contract.BootRecord, bool) {
		return contract.BootRecord{QemuPID: q.PID, QemuCreated: q.Created, NextRootOff: true}, true
	}
	if got, err := s.EffectiveDiagnosticPolicy(6, next, &q); err != nil || got != clamped {
		t.Fatalf("next boot record root-off = %+v / %v, want %+v", got, err, clamped)
	}

	// Nil callbacks and nil instance must not panic.
	bare := &Service{NextSvcsAvail: func(*avd.Instance) bool { return true }}
	if bare.NextDiagnosticsAvailable(nil, &q) {
		t.Fatal("nil instance should not report diagnostics available")
	}
	if !bare.NextDiagnosticsAvailable(next, &q) {
		t.Fatal("nil ReadBootRecord should not panic or hide available diagnostics")
	}

	wantErr := errors.New("corrupt")
	ReadOperationalDiagnostics = func(*root.Root) (map[int]diagnostics.State, error) {
		return nil, wantErr
	}
	if got, err := s.EffectiveDiagnosticPolicy(6, next, &q); !errors.Is(err, wantErr) || got != (diagnostics.State{}) {
		t.Fatalf("unreadable metadata = %+v / %v, want %v", got, err, wantErr)
	}
}

func TestLogcatAfterReregisterNextPolicy(t *testing.T) {
	savedDiag := ReadOperationalDiagnostics
	savedList := LogcatListProcesses
	t.Cleanup(func() {
		ReadOperationalDiagnostics = savedDiag
		LogcatListProcesses = savedList
	})

	dir := t.TempDir()
	avdDir := filepath.Join(dir, "avd", "mas_6.avd")
	if err := os.MkdirAll(avdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mas-avd.json"), []byte(`{"instances":{"6":{"engine":"next"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "avd", "mas_6.ini"), []byte("path="+avdDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := "PlayStore.enabled=yes\ntag.id=google_apis_playstore\nimage.sysdir.1=system-images/android-37.0/google_apis_playstore/x86_64/\n"
	if err := os.WriteFile(filepath.Join(avdDir, "config.ini"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	in, err := avd.Get(r, 6)
	if err != nil || !in.NextPlay() {
		t.Fatalf("fixture NextPlay = %v / %v, want true", in, err)
	}

	LogcatListProcesses = func(func(string) bool) ([]host.Process, error) { return nil, nil }
	q := host.Process{PID: 4242, Created: 1234}
	spec, supported := engine.For(engine.Next)
	wantNext := supported && spec.Setup != engine.SetupStock

	cases := []struct {
		name      string
		avail     bool
		diagOn    bool
		wantSu    bool
		wantGuard bool
	}{
		{name: "next ordinary rooted", avail: true, diagOn: false, wantSu: wantNext, wantGuard: wantNext},
		{name: "next rootless with stale diag", avail: false, diagOn: true, wantSu: false, wantGuard: wantNext},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ReadOperationalDiagnostics = func(*root.Root) (map[int]diagnostics.State, error) {
				if tc.diagOn {
					return map[int]diagnostics.State{6: {Enabled: true, Since: "2026-12-22T00:00:00Z"}}, nil
				}
				return map[int]diagnostics.State{}, nil
			}
			var suCmds []string
			var warnings []string
			var lockChecked bool
			var svc *Service
			svc = &Service{
				Root: r,
				Log: logx.New(func(level logx.Level, msg string) {
					if level == logx.Warn {
						warnings = append(warnings, msg)
					}
				}),
				ADB: adb.New(r, logx.Nop()),
				WithRuntime: func(rt *root.Root) *Service {
					cp := *svc
					cp.Root = rt
					return &cp
				},
				Instance:      func(i int) (*avd.Instance, error) { return avd.Get(r, i) },
				NextSvcsAvail: func(*avd.Instance) bool { return tc.avail },
				NextBufferScript: func(enabled bool) string {
					if enabled {
						return "logcat -b all -G 16M && 32M"
					}
					return "logcat -b all -G 16M"
				},
				LockHeld: func(int, string) bool {
					lockChecked = true
					return false
				},
				QemuOf: func(int) (host.Process, bool, error) {
					if lockChecked {
						return host.Process{}, false, nil
					}
					return q, true, nil
				},
				ReadBootRecord: func(int) (contract.BootRecord, bool) { return contract.BootRecord{}, false },
				Su: func(_ context.Context, _ int, cmd string, _ time.Duration) adb.Result {
					suCmds = append(suCmds, cmd)
					return adb.Result{Code: 0}
				},
			}
			svc.LogcatAfterReregister(r.Ports().Serial(6))
			if (len(suCmds) > 0) != tc.wantSu {
				t.Fatalf("su calls = %q, wantSu=%t", suCmds, tc.wantSu)
			}
			if tc.wantSu && !strings.Contains(suCmds[0], "16M") {
				t.Fatalf("unexpected buffer script: %q", suCmds)
			}
			if lockChecked != tc.wantGuard {
				t.Fatalf("ensure/wait reached = %t, want %t", lockChecked, tc.wantGuard)
			}
			for _, w := range warnings {
				if strings.Contains(w, "恢复日志缓冲区失败") {
					t.Fatalf("unexpected guest buffer warning: %q", w)
				}
			}
		})
	}
}
