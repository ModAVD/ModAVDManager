package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/host"
	"modavd/internal/hostsample"
)

func TestHostWatchCheckpointGapAndExit(t *testing.T) {
	h := hostHistory{dir: t.TempDir()}
	requests := t.TempDir()
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	sample := func() hostsample.Metrics { return hostsample.Metrics{GPU: hostsample.GPU{Status: "timeout"}} }
	tick := func(ended bool) {
		t.Helper()
		if err := h.tick(at, ended, 0, 4242, requests, sample); err != nil {
			t.Fatal(err)
		}
	}
	for n := 0; n < 74; n++ {
		tick(false)
		at = at.Add(5 * time.Second)
	}
	var checkpoint hostsample.Window
	if err := readHostJSON(filepath.Join(h.dir, hostsample.Current), &checkpoint, hostsample.MaxBytes); err != nil || len(checkpoint.Samples) != 60 {
		t.Fatalf("checkpoint: %v rows %d", err, len(checkpoint.Samples))
	}
	at = at.Add(time.Minute)
	ev := hostsample.Event{At: at, Reason: "emulator-hang", Instance: 3, QemuPID: 401}
	if err := saveHostJSON(filepath.Join(requests, "3-emulator-hang"), ev); err != nil {
		t.Fatal(err)
	}
	tick(false)
	assertWindow := func(file string) hostsample.Window {
		t.Helper()
		var saved hostsample.Window
		if err := readHostJSON(filepath.Join(h.dir, file), &saved, hostsample.MaxBytes); err != nil {
			t.Fatal(err)
		}
		return saved
	}
	gap := assertWindow(hostsample.IncidentName(0))
	if len(gap.Samples) != 60 || len(gap.Events) != 2 || gap.Events[0].IntervalMS != 65000 || gap.Events[1] != ev {
		t.Fatalf("gap rows=%d events=%+v", len(gap.Samples), gap.Events)
	}
	// A replacement owner recovers the last durable checkpoint after an abrupt end.
	h = hostHistory{dir: h.dir}
	if err := h.resume(at); err != nil {
		t.Fatal(err)
	}
	interrupted := assertWindow(hostsample.Interrupted)
	if interrupted.SavedAt != at {
		t.Fatalf("lost interrupted checkpoint: %v", interrupted.SavedAt)
	}
	ev.Reason = "qemu-exit"
	if err := saveHostJSON(filepath.Join(requests, "3-qemu-exit"), ev); err != nil {
		t.Fatal(err)
	}
	tick(true)
	exit := assertWindow(hostsample.IncidentName(1))
	if len(exit.Events) != 1 || exit.Events[0] != ev || len(exit.Samples) == 0 {
		t.Fatalf("exit: %+v", exit.Events)
	}
	h = hostHistory{dir: h.dir}
	if err := h.resume(at.Add(time.Minute)); err != nil || !h.last.IsZero() {
		t.Fatalf("clean handoff looks like a sampling gap: %v %v", h.last, err)
	}
	// Repeated incidents rotate in a fixed number of slots.
	for n := 0; n < 8; n++ {
		if err := h.recordEvents(at, requests, []hostsample.Event{ev}); err != nil {
			t.Fatal(err)
		}
	}
	matches, err := filepath.Glob(filepath.Join(h.dir, "host-samples-incident-*"))
	if err != nil || len(matches) != hostsample.IncidentCount {
		t.Fatalf("incident slots: %v, %v", matches, err)
	}
}

func TestHostWatchLogTrigger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qemu.log")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var tail hangTail
	for _, s := range []struct {
		chunk string
		found bool
	}{{"detected a hanging threa", false}, {"d", true}, {"\n", false}, {"No response for 1000", true}, {"\nOK", false}} {
		if _, err := f.WriteString(s.chunk); err != nil {
			t.Fatal(err)
		}
		if tail.read(path) != s.found {
			t.Fatalf("trigger after %q should be %v", s.chunk, s.found)
		}
	}
}

func TestHostWatchManagedStopMatchesProcess(t *testing.T) {
	m, _ := opsTestManager(t)
	w := bootWatch{m: m, i: 3, q: host.Process{PID: 999999, Created: 123}}
	if err := os.MkdirAll(m.Root.AvdHome(), 0755); err != nil {
		t.Fatal(err)
	}
	if !w.unexpectedQemuExit() {
		t.Fatal("unrequested exit suppressed")
	}
	m.recordStoppedQemu(3, w.q)
	if w.unexpectedQemuExit() {
		t.Fatal("completed stop labelled as unexpected")
	}
	w.q.Created++
	if !w.unexpectedQemuExit() {
		t.Fatal("stale stop marker suppressed exit")
	}
}

func TestDeleteClearsLastStop(t *testing.T) {
	m := New(managerTestRoot(t, 3), nil)
	m.recordStoppedQemu(3, host.Process{PID: 100, Created: 200})
	path := m.stoppedQemuPath(3)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Delete(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stop marker after delete: %v", err)
	}
}

func TestHostWatchRetriesOriginalGapWindow(t *testing.T) {
	h := hostHistory{dir: t.TempDir()}
	requests := t.TempDir()
	origin := time.Now()
	at := origin
	sample := func() hostsample.Metrics { return hostsample.Metrics{} }
	tick := func() error { return h.tick(at, false, 0, 4242, requests, sample) }
	if err := tick(); err != nil {
		t.Fatal(err)
	}
	// A directory in a fixed slot still appears in Stat but cannot be replaced by MoveFileEx.
	for i := 0; i < hostsample.IncidentCount; i++ {
		if err := os.Mkdir(filepath.Join(h.dir, hostsample.IncidentName(i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	at = at.Add(45 * time.Second)
	gapAt := at
	for n := 0; n < hostsample.WindowSize+1; n++ {
		if err := tick(); err == nil {
			t.Fatal("incident write unexpectedly succeeded")
		}
		at = at.Add(5 * time.Second)
	}
	if !h.rows[0].At.After(gapAt) {
		t.Fatal("fixture still retains pre-gap samples in live ring")
	}
	if h.last != at.Add(-5*time.Second) {
		t.Fatal("elapsed-time baseline lost its monotonic reading")
	}
	if err := os.Remove(filepath.Join(h.dir, hostsample.IncidentName(0))); err != nil {
		t.Fatal(err)
	}
	if err := tick(); err != nil {
		t.Fatal(err)
	}
	var got hostsample.Window
	if err := readHostJSON(filepath.Join(h.dir, hostsample.IncidentName(0)), &got, hostsample.MaxBytes); err != nil {
		t.Fatal(err)
	}
	if got.SavedAt != gapAt.UTC() || len(got.Events) != 1 || got.Events[0].IntervalMS != 45000 || len(got.Samples) != 2 || got.Samples[0].At != origin.UTC() || got.Samples[1].At != gapAt.UTC() {
		t.Fatalf("wrong gap window after retry: %+v", got)
	}
}

func TestHostWatchProtectsCheckpointDuringPromotionFailure(t *testing.T) {
	h := hostHistory{dir: t.TempDir()}
	origin := time.Now()
	h.add(hostsample.Reading{At: origin})
	if err := h.checkpoint("checkpoint", origin); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(h.dir, hostsample.Interrupted)
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	h = hostHistory{dir: h.dir}
	at := origin.Add(time.Minute)
	if err := h.resume(at); err == nil {
		t.Fatal("promotion unexpectedly succeeded")
	}
	h.add(hostsample.Reading{At: at})
	if err := h.checkpoint("checkpoint", at); err == nil {
		t.Fatal("overwrote predecessor after failed promotion")
	}
	if err := os.Remove(destination); err != nil {
		t.Fatal(err)
	}
	if err := h.checkpoint("checkpoint", at); err != nil {
		t.Fatal(err)
	}
	var old hostsample.Window
	if err := readHostJSON(destination, &old, hostsample.MaxBytes); err != nil || old.SavedAt != origin.UTC() || len(old.Samples) != 1 {
		t.Fatalf("original interrupted window: %+v, %v", old, err)
	}
}
