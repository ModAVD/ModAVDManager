// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// bootTestHooks replaces Start, Stop, the process scan and the idle timer, and restores them after the test.
func bootTestHooks(t *testing.T) *[]int {
	t.Helper()
	savedQemu, savedStart, savedStop, savedAfter := qemuScan, startForImport, stopForImport, tempBootAfter
	savedAlive, savedKill := bootLauncherAlive, bootKillTree
	t.Cleanup(func() {
		qemuScan, startForImport, stopForImport, tempBootAfter = savedQemu, savedStart, savedStop, savedAfter
		bootLauncherAlive, bootKillTree = savedAlive, savedKill
	})
	var stops []int
	stopForImport = func(_ *Service, _ context.Context, i int, _ host.Process) error {
		stops = append(stops, i)
		return nil
	}
	tempBootAfter = func(time.Duration, func()) *time.Timer { return time.NewTimer(time.Hour) }
	return &stops
}

// setTestVar sets *v for the test and restores it after (withVar lives in a Windows-only test file).
func setTestVar[T any](t *testing.T, v *T, val T) {
	t.Helper()
	old := *v
	*v = val
	t.Cleanup(func() { *v = old })
}

func bootRuns(q host.Process) {
	running := false
	qemuScan = func(indexes []int) map[int]host.Process {
		if !running {
			return map[int]host.Process{}
		}
		return map[int]host.Process{3: q}
	}
	startForImport = func(*Service, context.Context, int, BootOptions) (StartOutcome, error) {
		running = true
		return StartOutcome{Launched: true, Qemu: q}, nil
	}
}

func newBootTestManager(t *testing.T) *Service {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Root: r, Log: logx.Nop()}
}

func TestTemporaryBootStopsOnlyItsOwnRound(t *testing.T) {
	stops := bootTestHooks(t)
	ours := host.Process{PID: 10, Created: 100}
	bootRuns(ours)
	m := newBootTestManager(t)
	ctx := context.Background()

	// Browsing starts it; closing the dialog shuts exactly that boot down.
	if started, err := m.ensureInstanceRunning(ctx, 3); err != nil || !started {
		t.Fatalf("started=%v err=%v", started, err)
	}
	m.releaseTemporary(ctx, 3)
	if len(*stops) != 1 || (*stops)[0] != 3 {
		t.Fatalf("stops=%v", *stops)
	}

	// The user shuts it down and starts the same instance again: the old record names another boot.
	*stops = nil
	bootRuns(ours)
	if _, err := m.ensureInstanceRunning(ctx, 3); err != nil {
		t.Fatal(err)
	}
	qemuScan = func(indexes []int) map[int]host.Process {
		return map[int]host.Process{3: {PID: 11, Created: 101}}
	}
	m.releaseTemporary(ctx, 3)
	if len(*stops) != 0 {
		t.Fatalf("stopped the user's own boot: %v", *stops)
	}
}

func TestTemporaryBootClaimedByImportStopsOnce(t *testing.T) {
	stops := bootTestHooks(t)
	ours := host.Process{PID: 10, Created: 100}
	bootRuns(ours)
	m := newBootTestManager(t)
	ctx := context.Background()
	if _, err := m.ensureInstanceRunning(ctx, 3); err != nil {
		t.Fatal(err)
	}
	b, ok := m.claimTemporary(3)
	if !ok {
		t.Fatal("the browsing boot was not claimed")
	}
	// The dialog's end after the import took it over must not stop it a second time.
	m.releaseTemporary(ctx, 3)
	if len(*stops) != 0 {
		t.Fatalf("stopped before the import ended: %v", *stops)
	}
	m.stopStarted(ctx, b)
	if len(*stops) != 1 || (*stops)[0] != 3 {
		t.Fatalf("stops=%v", *stops)
	}
}

func TestTemporaryBootTimeoutReleasesIt(t *testing.T) {
	stops := bootTestHooks(t)
	ours := host.Process{PID: 10, Created: 100}
	bootRuns(ours)
	var expire func()
	tempBootAfter = func(_ time.Duration, f func()) *time.Timer {
		expire = f
		return time.NewTimer(time.Hour)
	}
	m := newBootTestManager(t)
	if _, err := m.ensureInstanceRunning(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	if expire == nil {
		t.Fatal("no idle timer")
	}
	expire()
	if len(*stops) != 1 {
		t.Fatalf("stops=%v", *stops)
	}
}

// A start canceled while it waited for the lock of a start the user runs launched nothing, so it owns nothing:
// the setup marker on disk names the user's qemu, and that boot is not shut down.
func TestCanceledStartWaitingForTheLockOwnsNothing(t *testing.T) {
	stops := bootTestHooks(t)
	user := host.Process{PID: 10, Created: 100}
	running := false
	qemuScan = func(indexes []int) map[int]host.Process {
		if !running {
			return map[int]host.Process{}
		}
		return map[int]host.Process{3: user}
	}
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &Service{Root: r, Log: logx.Nop()}
	b, err := json.Marshal(struct {
		QemuPID     uint32 `json:"qemu_pid"`
		QemuCreated uint64 `json:"qemu_created"`
	}{QemuPID: user.PID, QemuCreated: user.Created})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.AvdHome(), "."+root.AvdName(3)+".setup"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	startForImport = func(*Service, context.Context, int, BootOptions) (StartOutcome, error) {
		running = true // the user's start took the lock while this one waited
		return StartOutcome{}, context.Canceled
	}
	if _, err := m.ensureInstanceRunning(context.Background(), 3); err == nil {
		t.Fatal("the canceled start reported success")
	}
	m.releaseTemporary(context.Background(), 3)
	if len(*stops) != 0 {
		t.Fatalf("stopped the user's own boot: %v", *stops)
	}
}

// A start canceled after the launcher ran but before qemu registered is still this round's: the launcher is
// kept, and the qemu that registers as its child is stopped.
func TestCanceledStartAfterLauncherStopsTheRegisteredQemu(t *testing.T) {
	stops := bootTestHooks(t)
	launcher := host.Process{PID: 30, Created: 300}
	q := host.Process{PID: 31, Created: 301, PPID: 30}
	bootLauncherAlive = func(host.Process) bool { return true }
	scans := 0
	qemuScan = func([]int) map[int]host.Process {
		scans++
		if scans < 3 {
			return map[int]host.Process{}
		}
		return map[int]host.Process{3: q}
	}
	startForImport = func(*Service, context.Context, int, BootOptions) (StartOutcome, error) {
		return StartOutcome{Launched: true, Launcher: launcher}, context.Canceled
	}
	setTestVar(t, &startingQemuPoll, time.Millisecond)
	m := newBootTestManager(t)
	if _, err := m.ensureInstanceRunning(context.Background(), 3); err == nil {
		t.Fatal("the canceled start reported success")
	}
	m.releaseTemporary(context.Background(), 3)
	if len(*stops) != 1 || (*stops)[0] != 3 {
		t.Fatalf("stops=%v", *stops)
	}
}

// Qemu may register after the scan but just before the launcher exits.
func TestLauncherExitChecksRegistrationOnceMore(t *testing.T) {
	b := startedBoot{index: 3, launcher: host.Process{PID: 30, Created: 300}}
	for _, tc := range []struct {
		name      string
		q         host.Process
		wantStops int
	}{
		{"child", host.Process{PID: 31, PPID: 30, Created: 301}, 1},
		{"another launcher", host.Process{PID: 31, PPID: 20, Created: 301}, 0},
		{"older boot", host.Process{PID: 31, PPID: 30, Created: 299}, 0},
		{"no registration", host.Process{}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bootTestHooks(t)
			exited := false
			bootLauncherAlive = func(host.Process) bool {
				exited = true
				return false
			}
			bootKillTree = func(host.Process) error {
				t.Fatal("tried to end an exited launcher")
				return nil
			}
			scans, stops := 0, 0
			qemuScan = func([]int) map[int]host.Process {
				scans++
				if !exited || tc.q.PID == 0 {
					return nil
				}
				return map[int]host.Process{b.index: tc.q}
			}
			m := newBootTestManager(t)
			err := m.waitLauncherQemu(context.Background(), b, func(_ context.Context, q host.Process) {
				stops++
				if q != tc.q {
					t.Errorf("stopped %v, want %v", q, tc.q)
				}
			})
			if err != nil || scans != 2 || stops != tc.wantStops {
				t.Fatalf("scans=%d stops=%d err=%v, want 2 scans and %d stops", scans, stops, err, tc.wantStops)
			}
		})
	}
}

// A launcher whose qemu never registers is ended by the launcher's own identity after the wait.
func TestLauncherWithoutQemuIsEndedAfterTheWait(t *testing.T) {
	stops := bootTestHooks(t)
	launcher := host.Process{PID: 30, Created: 300}
	bootLauncherAlive = func(host.Process) bool { return true }
	var killed []host.Process
	bootKillTree = func(p host.Process) error {
		killed = append(killed, p)
		return nil
	}
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{} }
	setTestVar(t, &startingQemuWait, time.Millisecond)
	setTestVar(t, &startingQemuPoll, time.Millisecond)
	m := newBootTestManager(t)
	m.stopStarted(context.Background(), startedBoot{index: 3, launcher: launcher})
	if len(*stops) != 0 || len(killed) != 1 || killed[0] != launcher {
		t.Fatalf("stops=%v killed=%v", *stops, killed)
	}
}

// A boot that adb refused cannot be synced or shut down: closing the dialog leaves it running.
func TestRefusedTemporaryBootIsNotStopped(t *testing.T) {
	stops := bootTestHooks(t)
	bootRuns(host.Process{PID: 10, Created: 100})
	start := startForImport
	startForImport = func(m *Service, ctx context.Context, i int, opt BootOptions) (StartOutcome, error) {
		res, _ := start(m, ctx, i, opt)
		return res, contract.ErrADBRefused
	}
	m := newBootTestManager(t)
	if _, err := m.ensureInstanceRunning(context.Background(), 3); !errors.Is(err, contract.ErrADBRefused) {
		t.Fatalf("err %v, want the refusal", err)
	}
	m.releaseTemporary(context.Background(), 3)
	if len(*stops) != 0 {
		t.Fatalf("stopped a boot that adb refused: %v", *stops)
	}
}
