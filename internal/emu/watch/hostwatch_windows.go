// Copyright 2026 Ji Mao Cai
// SPDX-License-Identifier: AGPL-3.0-or-later

package watch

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

// recordMemory writes the memory line at once and every MemorySampleInterval (LogMemory decides which are kept).
func (w *BootWatch) recordMemory(ctx context.Context) {
	defer w.Probe.Close()
	if ctx.Err() == nil {
		w.LogMemory(time.Now())
	}
	ticker := time.NewTicker(MemorySampleInterval)
	defer ticker.Stop()
	w.WatchMemory(ctx, ticker.C)
}

// WatchHost follows the qemu log and coordinates root-wide Windows host sampling.
func (w *BootWatch) WatchHost(ctx context.Context) {
	if release, err := w.Q.HoldExitCode(); err == nil {
		defer release()
	}
	dir := w.S.Root.LogsDir()
	requests := filepath.Join(w.S.Root.AvdHome(), ".host-sample-requests")
	logPath := ""
	if w.S.OpenLogFile != nil {
		logPath = w.S.OpenLogFile(dir, root.AvdName(w.I)+"-", ".log")
	}
	if logPath == "" && w.S.NewestEmulatorLog != nil {
		logPath = w.S.NewestEmulatorLog(w.I, w.Q.StartedAt().Add(-time.Second))
	}
	var tail HangTail
	var lock *host.FileLock
	var sampler *hostsample.Sampler
	var history HostHistory
	var lastHang time.Time
	warned := false
	warn := func(err error) {
		if err != nil && !warned {
			w.S.log().Warnf("Host diagnostics: %v", err)
			warned = true
		}
	}
	signal := func(reason string, at time.Time) {
		e := hostsample.Event{At: at.UTC(), Reason: reason, Instance: w.I, QemuPID: w.Q.PID}
		if err := os.MkdirAll(requests, 0755); err != nil {
			warn(err)
			return
		}
		warn(SaveHostJSON(filepath.Join(requests, fmt.Sprintf("%d-%s", w.I, reason)), e))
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
		if tail.Read(logPath) {
			if lastHang.IsZero() || at.Sub(lastHang) >= time.Minute {
				signal("emulator-hang", at)
			}
			lastHang = at
		}
		if ended {
			final, ok, err := host.Lock(filepath.Join(w.S.Root.AvdHome(), ".host-sample-exit.lock"), 5*time.Second)
			warn(err)
			if ok {
				defer final.Unlock()
			}
		}
		if ended && w.UnexpectedQemuExit() {
			signal("qemu-exit", at)
		}
		if lock == nil {
			l, free, err := host.TryLock(filepath.Join(w.S.Root.AvdHome(), ".host-sample.lock"))
			warn(err)
			if free {
				lock = l
				sampler = hostsample.NewSampler()
				history.Dir = dir
				warn(history.Resume(at))
			}
		}
		if lock != nil {
			warn(history.Tick(at, ended, w.I, w.Q.PID, requests, sampler.Sample))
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

// Tick records one sample, processes pending incident events, and periodically checkpoints.
func (h *HostHistory) Tick(at time.Time, ended bool, instance int, pid uint32, requests string, sample func() hostsample.Metrics) (result error) {
	if h.retryRead {
		result = h.Resume(at)
	}
	var events []hostsample.Event
	gap := at.Sub(h.last)
	if !h.last.IsZero() && gap >= 30*time.Second {
		events = append(events, hostsample.Event{At: at.UTC(), Reason: "sampling-gap", Instance: instance, QemuPID: pid, IntervalMS: gap.Milliseconds()})
	}
	if !ended || len(h.rows) == 0 || len(events) > 0 {
		h.add(hostsample.Reading{At: at, Metrics: sample()})
	}
	result = errors.Join(result, h.recordEvents(at, requests, events))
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

func (h *HostHistory) recordEvents(at time.Time, requests string, events []hostsample.Event) error {
	if err := h.flushIncidents(); err != nil {
		for _, ev := range events {
			if len(h.pending) >= hostsample.IncidentCount {
				h.pending[len(h.pending)-1].AdditionalGaps++
			} else {
				h.queueIncident(at, ev, h.rows)
			}
		}
		return err
	}
	var pending []hostsample.Event
	var paths []string
	var err error
	if !h.retryRead {
		pending, paths, err = ClaimHostEvents(requests)
	}
	events = append(events, pending...)
	for _, ev := range events {
		rows := h.rows
		if ev.At.Before(h.started) || at.Sub(ev.At) > 30*time.Second {
			rows = RecentHostRows(h.rows, ev.At)
			if old := RecentHostRows(h.previous, ev.At); len(old) > 0 && (len(rows) == 0 || old[len(old)-1].At.After(rows[len(rows)-1].At)) {
				rows = old
			}
			if len(rows) == 0 {
				var interrupted hostsample.Window
				if e := ReadHostJSON(filepath.Join(h.Dir, hostsample.Interrupted), &interrupted, hostsample.MaxBytes); e == nil && len(interrupted.Samples) <= hostsample.WindowSize {
					rows = RecentHostRows(interrupted.Samples, ev.At)
				}
			}
		}
		h.queueIncident(at, ev, rows)
	}
	h.claimed = paths
	return errors.Join(err, h.flushIncidents())
}

// RecentHostRows returns measurements preceding at by at most five minutes.
func RecentHostRows(rows []hostsample.Reading, at time.Time) []hostsample.Reading {
	var matching []hostsample.Reading
	for _, r := range rows {
		if age := at.Sub(r.At); age >= 0 && age <= 5*time.Minute {
			matching = append(matching, r)
		}
	}
	return matching
}

func (h *HostHistory) queueIncident(at time.Time, event hostsample.Event, rows []hostsample.Reading) {
	for i := range h.pending {
		w := &h.pending[i]
		if len(w.Samples) == len(rows) && (len(rows) == 0 || w.Samples[0].At == rows[0].At && w.Samples[len(rows)-1].At == rows[len(rows)-1].At) {
			w.Events = append(w.Events, event)
			return
		}
	}
	h.pending = append(h.pending, hostsample.Window{SavedAt: at.UTC(), Reason: "incident", Events: []hostsample.Event{event}, Samples: slices.Clone(rows), MissingSamples: len(rows) == 0})
}

func (h *HostHistory) flushIncidents() error {
	for len(h.pending) > 0 {
		if err := h.incident(h.pending[0]); err != nil {
			return err
		}
		h.pending = h.pending[1:]
	}
	for _, path := range h.claimed {
		_ = os.Remove(path)
	}
	h.claimed = nil
	return nil
}

// HangTail scans newly appended emulator log bytes for hang markers.
type HangTail struct{ offset int64 }

// Read scans new bytes written to path since the previous Read.
func (t *HangTail) Read(path string) bool {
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

// HostHistory manages rolling host sample windows, checkpoints, and incident snapshots.
type HostHistory struct {
	Dir         string
	rows        []hostsample.Reading
	last, saved time.Time
	pending     []hostsample.Window
	started     time.Time
	previous    []hostsample.Reading
	retryRead   bool
	claimed     []string
	promote     bool
}

func (h *HostHistory) add(r hostsample.Reading) {
	h.last = r.At
	r.At = r.At.UTC()
	h.rows = append(h.rows, r)
	if len(h.rows) > hostsample.WindowSize {
		h.rows = h.rows[1:]
	}
}

// Resume loads prior checkpoint history and promotes interrupted checkpoints.
func (h *HostHistory) Resume(now time.Time) error {
	if h.started.IsZero() {
		h.started = now
	}
	path := filepath.Join(h.Dir, hostsample.Current)
	h.retryRead = true
	if err := os.MkdirAll(h.Dir, 0755); err != nil {
		return err
	}
	var old hostsample.Window
	err := ReadHostJSON(path, &old, hostsample.MaxBytes)
	if errors.Is(err, os.ErrNotExist) {
		h.retryRead = false
		return nil
	}
	if err != nil {
		h.retryRead = !errors.Is(err, ErrInvalidHostJSON)
		return err
	}
	h.retryRead = false
	if len(old.Samples) > hostsample.WindowSize {
		return errors.New("invalid host sample window")
	}
	h.previous = old.Samples
	h.promote = old.Reason == "checkpoint"
	if len(h.rows) == 0 {
		for _, r := range old.Samples {
			if age := now.Sub(r.At); age >= 0 && age <= 5*time.Minute {
				h.add(r)
			}
		}
		if old.Reason == "watch-ended" {
			h.last = time.Time{}
		}
	}
	return h.promoteCheckpoint()
}

func (h *HostHistory) promoteCheckpoint() error {
	if !h.promote {
		return nil
	}
	err := host.ReplaceFileDurable(filepath.Join(h.Dir, hostsample.Current), filepath.Join(h.Dir, hostsample.Interrupted))
	if err == nil {
		h.promote = false
	}
	return err
}

func (h *HostHistory) checkpoint(reason string, at time.Time) error {
	if h.retryRead {
		return errors.New("previous host checkpoint has not been read")
	}
	if err := h.promoteCheckpoint(); err != nil {
		return err
	}
	return SaveHostJSON(filepath.Join(h.Dir, hostsample.Current), hostsample.Window{SavedAt: at.UTC(), Reason: reason, Samples: h.rows})
}

func (h *HostHistory) incident(window hostsample.Window) error {
	oldest := 0
	var stamp time.Time
	for i := 0; i < hostsample.IncidentCount; i++ {
		stat, err := os.Stat(filepath.Join(h.Dir, hostsample.IncidentName(i)))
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
	return SaveHostJSON(filepath.Join(h.Dir, hostsample.IncidentName(oldest)), window)
}

// SaveHostJSON writes a bounded JSON file durably via temp file + ReplaceFileDurable.
func SaveHostJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > hostsample.MaxBytes {
		return errors.New("host sample window too large")
	}
	tmp := path + ".tmp"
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

// ErrInvalidHostJSON marks malformed or oversized host diagnostics JSON files.
var ErrInvalidHostJSON = errors.New("invalid host diagnostics JSON")

// ReadHostJSON reads and decodes a bounded JSON file using shared open semantics.
func ReadHostJSON(path string, dst any, maxBytes int64) error {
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
		return fmt.Errorf("%w: file too large", ErrInvalidHostJSON)
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidHostJSON, err)
	}
	return nil
}

// ClaimHostEvents claims pending incident request files left by follower watches.
func ClaimHostEvents(dir string) (events []hostsample.Event, paths []string, err error) {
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
			readErr := ReadHostJSON(claimed, &ev, 1024)
			if readErr != nil && !errors.Is(readErr, ErrInvalidHostJSON) {
				err = errors.Join(err, readErr)
				continue
			}
			if readErr != nil || ev.Instance != i || ev.Reason != reason || ev.At.IsZero() {
				_ = os.Remove(claimed)
				continue
			}
			events = append(events, ev)
			paths = append(paths, claimed)
		}
	}
	return events, paths, err
}

// UnexpectedQemuExit reports whether qemu exited outside a managed Stop.
func (w *BootWatch) UnexpectedQemuExit() bool {
	if code, known := w.Q.ExitCode(); known && code == 0 {
		return false
	}
	if w.S.stopping(w.I) {
		return false
	}
	return !w.S.ReadStoppedQemu(w.I).Names(w.Q)
}
