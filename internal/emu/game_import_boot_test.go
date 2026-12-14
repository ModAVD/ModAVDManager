// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// bootTestHooks replaces Start, Stop, the process scan and the idle timer, and restores them after the test.
func bootTestHooks(t *testing.T) *[]int {
	t.Helper()
	savedQemu, savedStart, savedStop, savedAfter := qemuScan, startForImport, stopForImport, tempBootAfter
	t.Cleanup(func() {
		qemuScan, startForImport, stopForImport, tempBootAfter = savedQemu, savedStart, savedStop, savedAfter
	})
	var stops []int
	stopForImport = func(_ *Manager, _ context.Context, i int, _ StopOptions) (*StopResult, error) {
		stops = append(stops, i)
		return &StopResult{Index: i}, nil
	}
	tempBootAfter = func(time.Duration, func()) *time.Timer { return time.NewTimer(time.Hour) }
	return &stops
}

func bootRuns(q host.Process) {
	running := false
	qemuScan = func(indexes []int) map[int]host.Process {
		if !running {
			return map[int]host.Process{}
		}
		return map[int]host.Process{3: q}
	}
	startForImport = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		running = true
		return &StartResult{Launched: true, qemu: q}, nil
	}
}

func newBootTestManager(t *testing.T) *Manager {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Manager{Root: r, Log: logx.Nop()}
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

// A start canceled after the emulator came up returns no result; the setup marker still names that boot, and only
// it is shut down.
func TestCanceledStartUsesMarkerIdentity(t *testing.T) {
	stops := bootTestHooks(t)
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	q := host.Process{PID: 20, Created: 200}
	b, err := json.Marshal(setupMarker{QemuPID: q.PID, QemuCreated: q.Created})
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Root: r, Log: logx.Nop()}
	if err := os.WriteFile(m.setupMarkerPath(3), b, 0o644); err != nil {
		t.Fatal(err)
	}
	running := false
	qemuScan = func(indexes []int) map[int]host.Process {
		if !running {
			return map[int]host.Process{}
		}
		return map[int]host.Process{3: q}
	}
	startForImport = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		running = true
		return nil, context.Canceled
	}
	if _, err := m.ensureInstanceRunning(context.Background(), 3); err == nil {
		t.Fatal("the canceled start reported success")
	}
	m.releaseTemporary(context.Background(), 3)
	if len(*stops) != 1 {
		t.Fatalf("stops=%v", *stops)
	}
}
