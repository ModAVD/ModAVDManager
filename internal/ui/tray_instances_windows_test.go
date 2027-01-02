//go:build windows

package ui

import (
	"slices"
	"testing"
	"time"

	"modavd/internal/emu"
)

func TestTrayInstancesUseCachedTargetsWithoutBossKeys(t *testing.T) {
	h, tray := trayHarness(t)
	// These targets have no boss keys and include both a hidden window and a headless new-engine
	// instance. Both still appear in the menu; only the classic headless instance is disabled.
	h.setTargets(emu.BossKeyTarget{Index: 9, Title: "background", Running: true, CanOpenWindow: true},
		emu.BossKeyTarget{Index: 1, Title: "hidden", Running: true, Windowed: true, CanOpenWindow: true,
			WindowVisibleKnown: true, WindowVisible: false},
		emu.BossKeyTarget{Index: 2, Title: "classic headless", Running: true})
	h.s.syncBossKeys()
	rows := tray.ev.instances()
	if len(rows) != 3 || rows[0].Index != 9 || rows[0].Status != "background" || !rows[0].Enabled ||
		rows[1].Index != 1 || rows[1].Status != "hidden" || !rows[1].Enabled ||
		rows[2].Index != 2 || rows[2].Status != "no-window" || rows[2].Enabled {
		t.Fatalf("tray rows: %+v", rows)
	}
	if keys := tray.registered(); len(keys) != 0 {
		t.Fatalf("unexpected boss keys for instances with none: %v", keys)
	}

	h.f.mu.Lock()
	h.f.bossErr = errFakeTaken
	h.f.mu.Unlock()
	h.s.syncBossKeys()
	if got := tray.ev.instances(); len(got) != len(rows) || got[0].Index != rows[0].Index {
		t.Fatalf("failed refresh discarded last good snapshot: %+v", got)
	}
}

func TestTrayInstanceActionDoesNotBlockTrayWorkerAndCoalesces(t *testing.T) {
	h, tray := trayHarness(t)
	h.f.put(3, emu.StatusOnline)
	h.f.put(4, emu.StatusOnline)
	gate := make(chan struct{})
	h.f.mu.Lock()
	h.f.windows = 1
	h.f.raiseGate = gate
	h.f.mu.Unlock()

	entered := make(chan struct{})
	tray.ev.open = func() { close(entered) }
	tray.ev.instance(3)
	waitUntil(t, "window job admission", func() bool { return len(h.s.listJobs()) == 1 })
	// The second callback must be able to run while RaiseWindow is blocked in a worker job.
	tray.ev.open()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("tray worker was blocked by the window action")
	}
	tray.ev.instance(3)
	tray.ev.instance(4)
	waitUntil(t, "both window jobs", func() bool {
		h.f.mu.Lock()
		defer h.f.mu.Unlock()
		return len(h.f.raised) == 2
	})
	close(gate)
	waitUntil(t, "both window jobs complete", func() bool {
		return h.s.jobs.running() == 0
	})
	h.f.mu.Lock()
	got := append([]int(nil), h.f.raised...)
	h.f.mu.Unlock()
	slices.Sort(got)
	if len(got) != 2 || got[0] != 3 || got[1] != 4 {
		t.Fatalf("duplicate/different-instance actions: %v", got)
	}
}

func TestTrayInstanceActionRefreshesAfterStaleSelection(t *testing.T) {
	h, tray := trayHarness(t)
	h.f.put(3, emu.StatusOffline)
	before := h.f.bossQueries.Load()
	tray.ev.instance(3)
	waitUntil(t, "stale instance job finished", func() bool {
		return h.s.jobs.running() == 0 && h.f.bossQueries.Load() > before
	})
	if len(h.s.listJobs()) == 0 || h.s.listJobs()[0].State != stateFailed {
		t.Fatalf("stale selection result: %+v", h.s.listJobs())
	}
}
