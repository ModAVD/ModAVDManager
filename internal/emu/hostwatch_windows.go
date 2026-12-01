package emu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"modavd/internal/host"
	"modavd/internal/hostsample"
	"modavd/internal/root"
)

// Each watch follows its qemu log. Only the holder of the root's sample lock opens
// performance counters. Other watches leave incident requests that survive their exit.
func (w *bootWatch) watchHost(ctx context.Context) {
	if release, err := w.q.HoldExitCode(); err == nil {
		defer release()
	}
	dir := w.m.Root.LogsDir()
	requests := filepath.Join(w.m.Root.AvdHome(), ".host-sample-requests")
	logPath := openLogFile(dir, root.AvdName(w.i)+"-", ".log")
	if logPath == "" {
		logPath = w.m.newestEmulatorLog(w.i, w.q.StartedAt().Add(-time.Second))
	}
	var tail hangTail
	var lock *host.FileLock
	var sampler *hostsample.Sampler
	var history hostHistory
	var lastHang time.Time
	warned := false
	warn := func(err error) {
		if err != nil && !warned {
			w.m.Log.Warnf("Host diagnostics: %v", err)
			warned = true
		}
	}
	signal := func(reason string, at time.Time) {
		e := hostsample.Event{At: at.UTC(), Reason: reason, Instance: w.i, QemuPID: w.q.PID}
		if err := os.MkdirAll(requests, 0755); err != nil {
			warn(err)
			return
		}
		// One slot per instance and reason bounds pending writes even if the owner dies.
		warn(saveHostJSON(filepath.Join(requests, fmt.Sprintf("%d-%s", w.i, reason)), e))
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	defer func() {
		if sampler != nil {
			sampler.Close()
		}
	}()
	for {
		at := time.Now()
		ended := ctx.Err() != nil
		if tail.read(logPath) {
			if lastHang.IsZero() || at.Sub(lastHang) >= time.Minute {
				signal("emulator-hang", at)
			}
			lastHang = at
		}
		// Serialize final notification and lock handoff when watches end together.
		if ended {
			final, ok, err := host.Lock(filepath.Join(w.m.Root.AvdHome(), ".host-sample-exit.lock"), 5*time.Second)
			warn(err)
			if ok {
				defer final.Unlock()
			}
		}
		if ended && w.unexpectedQemuExit() {
			signal("qemu-exit", at)
		}
		if lock == nil {
			l, free, err := host.TryLock(filepath.Join(w.m.Root.AvdHome(), ".host-sample.lock"))
			warn(err)
			if free {
				lock = l
				sampler = hostsample.NewSampler()
				history.dir = dir
				warn(history.resume(at))
			}
		}
		if lock != nil {
			warn(history.tick(at, ended, w.i, w.q.PID, requests, sampler.Sample))
		}

		if ended {
			if lock != nil {
				lock.Unlock()
			}
			return
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func (h *hostHistory) tick(at time.Time, ended bool, instance int, pid uint32, requests string, sample func() hostsample.Metrics) (result error) {
	var events []hostsample.Event
	gap := at.Sub(h.last)
	if !h.last.IsZero() && gap >= 30*time.Second {
		events = append(events, hostsample.Event{At: at.UTC(), Reason: "sampling-gap", Instance: instance, QemuPID: pid, IntervalMS: gap.Milliseconds()})
	}
	if !ended || len(h.rows) == 0 || len(events) > 0 {
		h.add(hostsample.Reading{At: at, Metrics: sample()})
	}
	result = h.recordEvents(at, requests, events)
	if ended || at.Sub(h.saved) >= time.Minute {
		reason := "checkpoint"
		if ended {
			reason = "watch-ended"
		}
		err := h.checkpoint(reason, at)
		result = errors.Join(result, err)
		if err == nil {
			h.saved = at
		}
	}
	return result
}

// A failed write keeps the original incident window while the live ring advances.
func (h *hostHistory) recordEvents(at time.Time, requests string, events []hostsample.Event) error {
	if h.pending != nil {
		if err := h.flushIncident(); err != nil {
			return err
		}
	}
	pending, paths, err := claimHostEvents(requests)
	events = append(events, pending...)
	if len(events) == 0 {
		return err
	}
	h.pending = &hostsample.Window{SavedAt: at.UTC(), Reason: "incident", Events: events, Samples: slices.Clone(h.rows)}
	h.claimed = paths
	return errors.Join(err, h.flushIncident())
}

func (h *hostHistory) flushIncident() error {
	if err := h.incident(*h.pending); err != nil {
		return err
	}
	for _, path := range h.claimed {
		_ = os.Remove(path)
	}
	h.claimed = nil
	h.pending = nil
	return nil
}

// Read at most the newest 256 KiB added since the last tick. Overlap catches a
// marker split between writes without treating an old complete marker as new.
type hangTail struct{ offset int64 }

func (t *hangTail) read(path string) bool {
	f, err := root.OpenShared(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	end := info.Size()
	if t.offset > end {
		t.offset = 0
	}
	if t.offset == end {
		return false
	}
	start := max(0, t.offset-int64(len("detected a hanging thread"))+1, end-(256<<10))
	b := make([]byte, end-start)
	n, err := f.ReadAt(b, start)
	if err != nil && err != io.EOF {
		return false
	}
	b = b[:n]
	previous := t.offset
	t.offset = start + int64(n)
	for _, marker := range [][]byte{[]byte("detected a hanging thread"), []byte("No response for")} {
		from := max(0, previous-start-int64(len(marker))+1)
		if from < int64(len(b)) && bytes.Contains(b[from:], marker) {
			return true
		}
	}
	return false
}

type hostHistory struct {
	dir         string
	rows        []hostsample.Reading
	last, saved time.Time
	pending     *hostsample.Window
	claimed     []string
	promote     bool
}

func (h *hostHistory) add(r hostsample.Reading) {
	h.last = r.At
	r.At = r.At.UTC()
	h.rows = append(h.rows, r)
	if len(h.rows) > hostsample.WindowSize {
		h.rows = h.rows[1:]
	}
}

func (h *hostHistory) resume(now time.Time) error {
	path := filepath.Join(h.dir, hostsample.Current)
	if err := os.MkdirAll(h.dir, 0755); err != nil {
		return err
	}
	var old hostsample.Window
	err := readHostJSON(path, &old, hostsample.MaxBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(old.Samples) > hostsample.WindowSize {
		return errors.New("invalid host sample window")
	}
	h.promote = old.Reason == "checkpoint"
	for _, r := range old.Samples {
		if age := now.Sub(r.At); age >= 0 && age <= 5*time.Minute {
			h.add(r)
		}
	}
	if old.Reason == "watch-ended" {
		h.last = time.Time{}
	}
	return h.promoteCheckpoint()
}

func (h *hostHistory) promoteCheckpoint() error {
	if !h.promote {
		return nil
	}
	err := host.ReplaceFileDurable(filepath.Join(h.dir, hostsample.Current), filepath.Join(h.dir, hostsample.Interrupted))
	if err == nil {
		h.promote = false
	}
	return err
}

func (h *hostHistory) checkpoint(reason string, at time.Time) error {
	if err := h.promoteCheckpoint(); err != nil {
		return err
	}
	return saveHostJSON(filepath.Join(h.dir, hostsample.Current), hostsample.Window{SavedAt: at.UTC(), Reason: reason, Samples: h.rows})
}

func (h *hostHistory) incident(window hostsample.Window) error {
	oldest := 0
	var stamp time.Time
	for i := 0; i < hostsample.IncidentCount; i++ {
		stat, err := os.Stat(filepath.Join(h.dir, hostsample.IncidentName(i)))
		if errors.Is(err, os.ErrNotExist) {
			oldest = i
			break
		}
		if err != nil {
			return err
		}
		if i == 0 || stat.ModTime().Before(stamp) {
			oldest, stamp = i, stat.ModTime()
		}
	}
	return saveHostJSON(filepath.Join(h.dir, hostsample.IncidentName(oldest)), window)
}

func saveHostJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > hostsample.MaxBytes {
		return errors.New("host sample window too large")
	}
	tmp := path + ".tmp"
	// Writers of a given slot are serialized by the watch or root lock.
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return host.ReplaceFileDurable(tmp, path)
}

func readHostJSON(path string, dst any, maxBytes int64) error {
	f, err := root.OpenShared(path)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > maxBytes {
		return errors.New("host diagnostics file too large")
	}
	return json.Unmarshal(b, dst)
}

func claimHostEvents(dir string) (events []hostsample.Event, paths []string, err error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	known := map[string]bool{}
	for _, e := range entries {
		known[e.Name()] = true
	}
	for i := 0; i <= root.MaxIndex; i++ {
		if !root.ValidIndex(i) {
			continue
		}
		for _, reason := range []string{"qemu-exit", "emulator-hang"} {
			name := fmt.Sprintf("%d-%s", i, reason)
			path := filepath.Join(dir, name)
			claimed := path + ".pending"
			if !known[name+".pending"] {
				if !known[name] {
					continue
				}
				if err := os.Rename(path, claimed); err != nil {
					return events, paths, err
				}
			}
			var ev hostsample.Event
			if err := readHostJSON(claimed, &ev, 1024); err != nil || ev.Instance != i || ev.Reason != reason || ev.At.IsZero() {
				_ = os.Remove(claimed)
				continue
			}
			events = append(events, ev)
			paths = append(paths, claimed)
		}
	}
	return events, paths, nil
}

func (m *Manager) recordStoppedQemu(i int, p host.Process) {
	// Stop still owns the stop lock. A later observer can identify the same
	// qemu even after a subsequent instance reuses its PID.
	_ = saveHostJSON(m.stoppedQemuPath(i), bootRecord{QemuPID: p.PID, QemuCreated: p.Created})
}

func (w *bootWatch) unexpectedQemuExit() bool {
	if code, known := w.q.ExitCode(); known && code == 0 {
		return false
	}
	if w.m.stopping(w.i) {
		return false
	}
	var stopped bootRecord
	return readHostJSON(w.m.stoppedQemuPath(w.i), &stopped, 1024) != nil || !stopped.names(w.q)
}
