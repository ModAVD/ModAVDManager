//go:build darwin && arm64 && cgo

package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/macos"
	"modavd/internal/root"
	"modavd/internal/windowfps"
	"modavd/internal/windowrec"
)

func TestNextDisplayFPSPreference(t *testing.T) {
	if !engineCapsOn(root.DarwinPlatform(), engine.Next, true).WindowFPS ||
		engineCapsOn(root.DarwinPlatform(), engine.Next, false).WindowFPS {
		t.Fatal("window FPS requires native display support")
	}
	m, i := stockInstance(t)
	for _, on := range []bool{true, false} {
		result, err := m.Update(t.Context(), i, UpdateRequest{ShowWindowFPS: &on})
		if err != nil {
			t.Fatal(err)
		}
		if result.AppliesNextBoot || result.Instance.Config.ShowWindowFPS != on ||
			windowfps.Enabled(m.Root.InstanceMeta(i)) != on || result.Applied["show_window_fps"] != on {
			t.Fatalf("wrong window FPS preference for %v", on)
		}
	}
}

// ==================== next_lease_darwin_test.go ====================
func TestNextLaunchReservationIsNotAnOfflineInstance(t *testing.T) {
	m := bootTestManager(t)
	r := m.Root
	if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	const i = 1
	if m.nextLeasePresent(i) {
		t.Fatal("invented a reservation")
	}
	spawn := emuboot.WithNextLease(t.Context(), r, i, m.admitMacNext, func(string, []string, host.StartOptions) (host.Process, error) {
		t.Fatal("spawn despite failed admission")
		return host.Process{}, nil
	})
	reject := func() {
		t.Helper()
		if _, err := spawn(filepath.Join(r.EngineEmulatorDir(), "emulator"), nil, host.StartOptions{}); err == nil {
			t.Fatal("admitted a second launcher")
		}
	}
	reject() // no verified program or tools
	if m.nextLeasePresent(i) {
		t.Fatal("preflight failure left a reservation")
	}
	for _, dir := range []string{filepath.Join(r.AvdHome(), root.AvdName(i)+".avd"), r.EngineEmulatorDir(), r.CoreDir()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	l, err := r.NewNextLease(i)
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"intent", "launching"} {
		l.Phase = phase
		if phase == "launching" {
			l.Launcher = root.NextProcess{PID: 1234, Created: 10}
		}
		if err := r.WriteNextLease(l); err != nil {
			t.Fatal(err)
		}
		reject()
		if !m.nextLeasePresent(i) || m.nextVacant(i) == nil || emuboot.NextReleased(r, l) {
			t.Fatalf("retired %s without a bound QEMU", phase)
		}
		if got, err := r.ReadNextLease(i); err != nil || got != l {
			t.Fatalf("lost %s reservation: %v", phase, err)
		}
	}
	if err := os.WriteFile(r.NextLeasePath(i), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	if !m.nextLeasePresent(i) || m.nextVacant(i) == nil {
		t.Fatal("treated invalid evidence as an offline instance")
	}
	if data, err := os.ReadFile(r.NextLeasePath(i)); err != nil || string(data) != "{" {
		t.Fatal("overwrote unreadable evidence")
	}
}

func TestMacNextSpawnRollbackAndRetry(t *testing.T) {
	m := bootTestManager(t)
	r := m.Root
	const i = 1
	if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(r.AvdHome(), root.AvdName(i)+".avd"), r.EngineEmulatorDir(), r.CoreDir()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// No real guest, ADB server or SDK. Only substitute host admission and
	// exec. Both attempts go through Spawn and the actual lock and journal.
	exe := filepath.Join(r.EngineEmulatorDir(), "emulator")
	var ids []string
	admit := func(ctx context.Context, l root.NextLease, path string) error {
		if l.Instance != i || l.Phase != "intent" || path != exe || ctx.Err() != nil {
			t.Fatal("bad admission")
		}
		return nil
	}
	spawn := emuboot.WithNextLease(t.Context(), r, i, admit, func(path string, args []string, opt host.StartOptions) (host.Process, error) {
		l, err := r.ReadNextLease(i)
		if err != nil || path != exe || l.Phase != "intent" || !slices.Contains(opt.Env, root.LaunchIDEnv+"="+l.LaunchID) {
			t.Fatalf("missing intent at exec: %+v %v", l, err)
		}
		ids = append(ids, l.LaunchID)
		if len(ids) == 1 {
			return host.Process{}, errs.BeforeStart(os.ErrPermission)
		}
		return host.Process{PID: 12345, Created: 2222}, nil
	})
	run := func() (host.Process, error) {
		return hostlaunch.Spawn(t.Context(), r, i, hostlaunch.SpawnPlan{Engine: engine.Next, LogPath: filepath.Join(r.Dir, "logs", "boot.log")}, hostlaunch.SpawnEffects{
			Executable:  func(*root.Root, engine.Kind) string { return exe },
			Environment: func(*root.Root, bool, engine.Kind, int, string, ...string) ([]string, error) { return nil, nil },
			Start:       spawn,
		})
	}
	if _, err := run(); !errs.DidNotStart(err) || !errors.Is(err, os.ErrPermission) || errs.CodeOf(err) != errs.LaunchFailed || m.nextLeasePresent(i) {
		t.Fatalf("first exec: %v", err)
	}
	p, err := run()
	if err != nil || len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("retry: %v, ids %v", err, ids)
	}
	l, err := r.ReadNextLease(i)
	if err != nil || l.Phase != "launching" || l.Launcher != emuboot.NextProcess(p) || l.LaunchID != ids[1] {
		t.Fatalf("retry journal: %+v %v", l, err)
	}
}

func TestMacNextRejectsInvalidBootIDBeforeADB(t *testing.T) {
	// No ADB client. Invalid IDs must return before opening either transport.
	for _, id := range []string{"", "not-a-uuid"} {
		if err := (&Manager{}).readyMacNext(t.Context(), 0, host.Process{}, id); errs.CodeOf(err) != errs.Busy {
			t.Fatalf("bad boot ID %q: %v", id, err)
		}
	}
}

// Model the interval after emu kill, when both processes are gone but Stop
// still owns its operation lock and has not yet taken the lease lock again.
func TestMacNextDrainOwnership(t *testing.T) {
	m := bootTestManager(t)
	r := m.Root
	const i = 1
	if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(r.AvdHome(), root.AvdName(i)+".avd"), r.EngineEmulatorDir(), r.CoreDir()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	l, err := r.NewNextLease(i)
	if err != nil {
		t.Fatal(err)
	}
	l.Launcher = root.NextProcess{PID: 999991, Created: 1}
	l.QEMU = root.NextProcess{PID: 999992, Created: 2}
	l.Phase, l.BootID = "draining", "cccfb894-e651-41c7-83d3-518a62c0b15a"
	if !emuboot.NextReleased(r, l) {
		t.Fatal("test root is not vacant")
	}
	for _, tc := range []struct {
		name  string
		check func() error
	}{
		{"start", func() error { return m.nextVacant(i) }},
		{"create cleanup", func() error { return m.stopAndWait(t.Context(), i) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stop, ok, err := m.tryOperationLock(i, "stop")
			if err != nil || !ok {
				t.Fatalf("taking stop lock: %v", err)
			}
			defer stop.Unlock()
			if err := r.WriteNextLease(l); err != nil {
				t.Fatal(err)
			}
			if err := tc.check(); errs.CodeOf(err) != errs.Busy {
				t.Fatalf("active Stop lost ownership: %v", err)
			}
			if now, err := r.ReadNextLease(i); err != nil || now != l {
				t.Fatalf("draining lease changed: %+v, %v", now, err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if method, synced, err := m.waitNextExit(ctx, l); err != nil || !synced || method != "emu_kill" || m.nextLeasePresent(i) {
				t.Fatalf("final drain: %q %v %v", method, synced, err)
			}
			if err := r.WriteNextLease(l); err != nil {
				t.Fatal(err)
			}
			stop.Unlock() // Simulate a stopped or crashed owner leaving its file behind.
			if err := tc.check(); err != nil || m.nextLeasePresent(i) {
				t.Fatalf("abandoned drain not retired: %v", err)
			}
		})
	}
	t.Run("stop retry", func(t *testing.T) {
		stop, ok, err := m.tryOperationLock(i, "stop")
		if err != nil || !ok {
			t.Fatalf("taking stop lock: %v", err)
		}
		defer stop.Unlock()
		replacement := l
		replacement.LaunchID += "-new"
		if err := r.WriteNextLease(replacement); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		if _, _, err := m.waitNextExit(ctx, l); errs.CodeOf(err) != errs.Busy {
			t.Fatalf("accepted a different launch: %v", err)
		}
		if got, err := r.ReadNextLease(i); err != nil || got != replacement {
			t.Fatalf("different launch was changed: %+v, %v", got, err)
		}
		if err := m.unregisteredLauncher(i); err != nil || m.nextLeasePresent(i) {
			t.Fatalf("stop lock owner could not retire abandoned drain: %v", err)
		}
	})
}

// ==================== selection_darwin_test.go ====================
// Seed existing metadata directly. No new Next installation, real process,
// guest or private ADB server is involved in these management operations.
func TestStoredNextWithoutPreview(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "0")
	m := bootTestManager(t)
	const i = 3
	if err := os.MkdirAll(avd.Dir(m.Root, i), 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{avd.IniPath(m.Root, i), avd.ConfigPath(m.Root, i)} {
		cfg := []byte("target=android-37.0\nimage.sysdir.1=" + root.MacOSNextImageDir + "/\nabi.type=arm64-v8a\nhw.cpu.arch=arm64\ntag.id=google_apis_playstore\n")
		if err := os.WriteFile(path, cfg, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
		root.InstanceEngineKey: jsonord.NewString(string(engine.Next)),
		"diagnostics":          jsonord.NewBool(true),
	}); err != nil {
		t.Fatal(err)
	}
	setTestVar(t, &qemuScan, func([]int) map[int]host.Process { return nil })
	list, err := m.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Engines) != 1 || list.Engines[0].Kind != string(engine.Next) || len(list.Instances) != 1 || list.Instances[0].Engine != string(engine.Next) {
		t.Fatalf("creation options %v, instances %+v", list.Engines, list.Instances)
	}
	row := list.Instances[0]
	if row.CreatedAt != "" || row.EngineCaps == nil || !row.EngineCaps.WindowHide {
		t.Fatalf("missing timestamp or window capability: %+v", row)
	}
	for _, created := range []string{"2026-12-28T12:00:01", "2026-12-28T12:00:02"} {
		if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"createdAt": jsonord.NewString(created)}); err != nil {
			t.Fatal(err)
		}
		updated, err := m.List(t.Context())
		if err != nil || len(updated.Instances) != 1 || updated.Instances[0].CreatedAt != created {
			t.Fatalf("did not pick up slot replacement: %+v, %v", updated, err)
		}
	}
	if d, err := m.readDiagnosticPolicy(i); err != nil || !d.Enabled {
		t.Fatalf("diagnostic policy %+v, %v", d, err)
	}

	// Inject only the stop effects. Live process ownership is independently
	// exercised by the two-workspace headless test.
	q := host.Process{PID: 42, Created: 100}
	setTestVar(t, &qemuScan, func([]int) map[int]host.Process { return map[int]host.Process{i: q} })
	synced := false
	setTestVar(t, &stopOpsOf, func(_ *Manager, _ context.Context, index int, proc host.Process) stopOps {
		if index != i || proc != q {
			t.Fatalf("stop targeted %d/%+v", index, proc)
		}
		return stopOps{
			Prepare: func() (string, string) { return "", "" },
			Home:    func(time.Duration) (bool, string) { return false, "" },
			Sync:    func(time.Duration) (bool, string) { synced = true; return true, "" },
			Graceful: func(time.Duration) string {
				if !synced {
					t.Fatal("shutdown before sync")
				}
				return ""
			},
		}
	})
	stop, err := m.Stop(t.Context(), i, StopOptions{})
	if err != nil || !synced || stop.Method != "graceful" {
		t.Fatalf("stop: %+v, %v", stop, err)
	}
}

// ==================== display_darwin_test.go ====================
type fakeDisplayGuest struct {
	failure string
	stream  *os.File
}

const displayTestBoot = "abcdef01-1000-4000-8000-000000000000"

func (g *fakeDisplayGuest) GuestID(context.Context) (string, error) {
	switch g.failure {
	case "guest":
		return "", os.ErrDeadlineExceeded
	case "rebooted":
		return "abcdef01-1000-4000-8000-000000000001", nil
	}
	return displayTestBoot, nil
}
func (g *fakeDisplayGuest) Heartbeat(context.Context, string) (*os.File, error) {
	if g.failure == "heartbeat" {
		return nil, os.ErrDeadlineExceeded
	}
	f, err := os.Open(os.DevNull)
	g.stream = f
	return f, err
}
func (*fakeDisplayGuest) DisplayCredential() (int, []byte, error) {
	panic("credential read before Attach")
}

func displayTestLease(t *testing.T, m *Manager) root.NextLease {
	t.Helper()
	r := m.Root
	if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(r.AvdHome(), "mas_0.avd"), r.EngineEmulatorDir(), r.CoreDir()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	l, err := r.NewNextLease(0)
	if err != nil {
		t.Fatal(err)
	}
	l.Phase, l.BootID = "ready", displayTestBoot
	l.Launcher, l.QEMU = root.NextProcess{PID: 111, Created: 1}, root.NextProcess{PID: 222, Created: 2}
	if err := r.WriteNextLease(l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestW2RevokeWarning(t *testing.T) {
	t.Setenv("MODAVD_NEXT_DISPLAY", "")
	m := bootTestManager(t)
	l := displayTestLease(t, m)
	var warnings []string
	m.Log = logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	})
	m.revokeNextDisplay(t.Context(), l)
	if len(warnings) != 0 {
		t.Fatal("unexpected warning for a headless instance")
	}
	self, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("self")
	}
	rec := windowRecord{PID: self.PID, Created: self.Created, Protocol: 1, State: "active", Engine: string(engine.Next),
		QemuPID: l.QEMU.PID, QemuCreated: l.QEMU.Created, BootID: l.BootID, LaunchID: l.LaunchID,
		GrantRequestID: macos.DisplayID(), Rendezvous: macos.DisplayID()[:16], WindowSessionID: macos.DisplayID()}
	if err := windowrec.WriteNext(m.Root, l.Instance, rec); err != nil {
		t.Fatal(err)
	}
	// A late exit from W1 on the same boot must never clear W2, even
	// if the two records differ only in their window session.
	old := rec
	old.WindowSessionID = macos.DisplayID()
	if m.currentDisplay(l, old) {
		t.Fatal("previous window still owns input")
	}
	if err := m.clearExitedDisplay(old, l); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.readNextDisplay(l.Instance); !ok || got != rec {
		t.Fatal("late exit removed a replacement holder")
	}
	m.revokeNextDisplay(t.Context(), l)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "display_unavailable") {
		t.Fatal("missing warning for an unreachable holder")
	}
	for _, private := range []string{m.Root.Dir, rec.BootID, rec.LaunchID, rec.Rendezvous, rec.GrantRequestID, rec.WindowSessionID} {
		if strings.Contains(warnings[0], private) {
			t.Fatal("warning leaked session details")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	m.retireExitedDisplay(ctx, l)
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal("did not give the live display time to drain")
	}
	if got, ok := m.readNextDisplay(l.Instance); !ok || got != rec {
		t.Fatal("unconfirmed revocation removed a live holder")
	}
	rec.Created++ // The recorded process incarnation is gone.
	if err := windowrec.WriteNext(m.Root, l.Instance, rec); err != nil {
		t.Fatal(err)
	}
	other := l
	other.LaunchID = macos.DisplayID()
	m.retireExitedDisplay(t.Context(), other)
	if got, ok := m.readNextDisplay(l.Instance); !ok || got != rec {
		t.Fatal("removed a record from another boot")
	}
	lock, ok, err := m.tryOperationLock(l.Instance, "window")
	if err != nil || !ok {
		t.Fatalf("hold window lock: acquired=%v err=%v", ok, err)
	}
	defer lock.Unlock()
	synctest.Test(t, func(t *testing.T) {
		short, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		defer cancel()
		m.retireExitedDisplay(short, l)
		if !errors.Is(short.Err(), context.DeadlineExceeded) {
			t.Fatal("gave up on the busy window lock before the deadline")
		}
		if got, ok := m.readNextDisplay(l.Instance); !ok || got != rec {
			t.Fatal("removed a record without the window lock")
		}
		time.AfterFunc(20*time.Millisecond, lock.Unlock)
		m.retireExitedDisplay(t.Context(), l)
	})
	if _, err := os.Lstat(windowrec.Path(m.Root, l.Instance)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale record after verified exit")
	}
}

func TestW2ReserveRetry(t *testing.T) {
	for _, stage := range []string{"session", "guest", "rebooted", "heartbeat", "launch", "cancel", "conflict", "write"} {
		t.Run(stage, func(t *testing.T) {
			m := bootTestManager(t)
			l := displayTestLease(t, m)
			session := &fakeDisplayGuest{failure: stage}
			calls, discarded := 0, 0
			open := func() (displayGuest, error) {
				if session.failure == "session" {
					return nil, os.ErrPermission
				}
				return session, nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			path := m.windowRecordPath(0)
			if stage == "write" {
				if os.Geteuid() == 0 {
					t.Skip("directory permissions cannot prevent root from writing")
				}
				// Leave the lock usable but prevent journal creation.
				if err := os.WriteFile(m.lockPath(0, "window"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				dir := filepath.Dir(path)
				if err := os.Chmod(dir, 0500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
			}
			launch := func(context.Context, string) (host.Process, func(bool), error) {
				calls++
				if session.stream == nil {
					t.Fatal("launch before heartbeat")
				}
				if m.lockHeld(0, "window") {
					t.Fatal("blocked Revoke during launch")
				}
				switch session.failure {
				case "launch":
					return host.Process{}, nil, macos.ErrDisplayBinding
				case "cancel":
					cancel()
				case "conflict":
					// Simulate a competing, unreadable holder. Never clear it.
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal(err)
					}
				}
				process, ok := host.FindProcess(uint32(os.Getpid()))
				if !ok {
					t.Fatal("self")
				}
				return process, func(abandon bool) {
					if abandon {
						discarded++
					}
				}, nil
			}
			_, err := m.reserveDisplay(ctx, l, open, launch)
			if err == nil {
				t.Fatal("injected failure ignored")
			}
			if stage == "write" {
				if !errors.Is(err, os.ErrPermission) || os.Chmod(filepath.Dir(path), 0700) != nil {
					t.Fatal("unexpected write result", err)
				}
			}
			if stage == "conflict" {
				if err := os.Remove(path); err != nil {
					t.Fatal("removed competing holder", err)
				}
			}
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatal("left pending record")
			}
			if session.stream != nil {
				if _, err := session.stream.Stat(); !errors.Is(err, os.ErrClosed) {
					t.Fatal("open heartbeat")
				}
			}
			switch stage {
			case "cancel", "write", "conflict":
				if calls != 1 || discarded != 1 {
					t.Fatal("did not abandon own launch")
				}
			case "launch":
				if calls != 1 || discarded != 0 {
					t.Fatal("unexpected launch")
				}
			default:
				if calls != 0 {
					t.Fatal("failed guest check launched a window")
				}
			}
			session.failure = ""
			r, err := m.reserveDisplay(t.Context(), l, open, launch)
			if err != nil || r.offer == nil || r.rec.State != "pending" || !m.currentDisplay(l, r.rec) {
				t.Fatal("immediate retry failed", err)
			}
			existing, err := m.reserveDisplay(t.Context(), l, func() (displayGuest, error) {
				t.Fatal("reused holder requested credentials")
				return nil, nil
			}, nil)
			if err != nil || existing.rec != r.rec || existing.offer != nil {
				t.Fatal("duplicate launch", err)
			}
			// A lost Attach receipt must leave the journal recoverable. An
			// offer that never left this process must be rolled back instead.
			r.offer.Sent = stage == "heartbeat"
			before := discarded
			m.releaseDisplay(0, r)
			if _, err := session.stream.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatal("heartbeat copy still open")
			}
			if r.offer.Sent {
				if discarded != before || !m.currentDisplay(l, r.rec) {
					t.Fatal("discarded a sent offer")
				}
			} else if _, err := os.Lstat(path); !os.IsNotExist(err) || discarded != before+1 {
				t.Fatal("did not roll back an unsent offer")
			}
		})
	}
}
