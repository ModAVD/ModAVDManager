// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

// A source instance started only to browse its apps or to import from it is ours to shut down again. What
// identifies that boot is the qemu's PID and creation time (host.Process), or the launcher identity in the
// setup marker before qemu registers. This file keeps that record between the browse request and the import
// (or the dialog's end), and only ever stops the very boot it recorded.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// startedBoot is one boot this process launched: how to recognize it later.
type startedBoot struct {
	index    int
	qemu     host.Process // the qemu this round launched or saw
	launcher host.Process // the emulator.exe this round started, named until qemu registers
}

func (b startedBoot) known() bool {
	return b.qemu.PID != 0 || b.launcher.PID != 0
}

// names: q is the process of this boot. A recorded qemu is the same judgement Stop uses for one boot
// (differentBootProcess). Only the launcher recorded: q is its child and not older than it, as setupMarker.matches
// judges a marker written at the launch.
func (b startedBoot) names(q host.Process) bool {
	if q.PID == 0 || q.Created == 0 {
		return false
	}
	if b.qemu.PID != 0 {
		return !differentBootProcess(b.qemu, q)
	}
	return b.launcher.PID != 0 && b.launcher.Created != 0 && q.PPID == b.launcher.PID && q.Created >= b.launcher.Created
}

type tempBoot struct {
	boot  startedBoot
	timer *time.Timer
}

// tempBootRegistry is shared by every Manager of one root in this process (the page builds a
// Manager per request, and the import that follows a browse is another request).
type tempBootRegistry struct {
	mu      sync.Mutex
	entries map[int]*tempBoot
}

// tempBoots are the registries by root directory. A root keeps its registry for the process's
// lifetime; the entries in it come and go.
var (
	tempBootsMu sync.Mutex
	tempBoots   = map[string]*tempBootRegistry{}
)

func newTempBootRegistry() *tempBootRegistry {
	return &tempBootRegistry{entries: map[int]*tempBoot{}}
}

// tempBootTimeout: how long a browsing-started instance is kept when no import takes it over and no browse
// ends it. Long enough to pick apps after the list loaded; short enough not to leave a headless machine on.
var tempBootTimeout = 10 * time.Minute

// tempBootAfter schedules that release; a test replaces it to run the callback by hand.
var tempBootAfter = time.AfterFunc

// tempBootNow returns the current time; tests replace it to advance expiration deterministically.
var tempBootNow = time.Now

const tempBootLockWait = 5 * time.Second

type tempBootProc struct {
	PID     uint32 `json:"pid"`
	Created uint64 `json:"created"`
	PPID    uint32 `json:"ppid"`
}

type tempBootRecord struct {
	Index       int          `json:"index"`
	Qemu        tempBootProc `json:"qemu"`
	Launcher    tempBootProc `json:"launcher"`
	ExpiresUnix int64        `json:"expires_unix"`
}

func (r tempBootRecord) expired(now time.Time) bool {
	return r.ExpiresUnix <= now.Unix()
}

func (r tempBootRecord) toBoot() startedBoot {
	return startedBoot{
		index:    r.Index,
		qemu:     host.Process{PID: r.Qemu.PID, Created: r.Qemu.Created, PPID: r.Qemu.PPID},
		launcher: host.Process{PID: r.Launcher.PID, Created: r.Launcher.Created, PPID: r.Launcher.PPID},
	}
}

func (b startedBoot) toRecord(expires time.Time) tempBootRecord {
	return tempBootRecord{
		Index:       b.index,
		Qemu:        tempBootProc{PID: b.qemu.PID, Created: b.qemu.Created, PPID: b.qemu.PPID},
		Launcher:    tempBootProc{PID: b.launcher.PID, Created: b.launcher.Created, PPID: b.launcher.PPID},
		ExpiresUnix: expires.Unix(),
	}
}

func sameStartedBoot(a, b startedBoot) bool {
	return a.index == b.index &&
		a.qemu.PID == b.qemu.PID && a.qemu.Created == b.qemu.Created && a.qemu.PPID == b.qemu.PPID &&
		a.launcher.PID == b.launcher.PID && a.launcher.Created == b.launcher.Created && a.launcher.PPID == b.launcher.PPID
}

func (m *Service) tempBootPath(i int) string {
	if m == nil || m.Root == nil {
		return ""
	}
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".tempboot.json")
}

func (m *Service) tempBootLockPath(i int) string {
	if m == nil || m.Root == nil {
		return ""
	}
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".tempboot.lock")
}

func (m *Service) lockTempBoot(i int) (func(), bool) {
	p := m.tempBootLockPath(i)
	if p == "" {
		return func() {}, false
	}
	l, ok, err := host.Lock(p, tempBootLockWait)
	if err != nil {
		if errs.CodeOf(err) == errs.Unsupported {
			return func() {}, true
		}
		m.log().Debugf("game import: lock temp boot %s: %v", p, err)
		return func() {}, false
	}
	if !ok {
		m.log().Debugf("game import: lock temp boot %s timed out", p)
		return func() {}, false
	}
	return l.Unlock, true
}

func readTempBootFile(path string, i int) (rec tempBootRecord, valid bool, exists bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return tempBootRecord{}, false, !errors.Is(err, os.ErrNotExist)
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return tempBootRecord{}, false, true
	}
	if rec.Index != i || !rec.toBoot().known() {
		return tempBootRecord{}, false, true
	}
	return rec, true, true
}

func removeIfExists(path string, log *logx.Logger) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Debugf("game import: remove temp boot %s: %v", path, err)
	}
}

func (m *Service) clearInMemoryEntryLocked(r *tempBootRegistry, i int) {
	if e := r.entries[i]; e != nil {
		delete(r.entries, i)
		if e.timer != nil {
			e.timer.Stop()
		}
	}
}

func tempBootMatches(b startedBoot, q host.Process, running bool) bool {
	switch {
	case running:
		return b.names(q)
	case b.qemu.PID != 0:
		// Its qemu was there and is gone: that boot is over.
		return false
	default:
		return bootLauncherAlive(b.launcher)
	}
}

// startForImport and stopForImport are Start and Stop for the temporary boots; tests replace them.
var startForImport = func(m *Service, ctx context.Context, i int, opt BootOptions) (StartOutcome, error) {
	if m.Start == nil {
		return StartOutcome{}, nil
	}
	return m.Start(ctx, i, opt)
}
var stopForImport = func(m *Service, ctx context.Context, i int, expect host.Process) error {
	if m.StopExpect == nil {
		return nil
	}
	return m.StopExpect(ctx, i, expect)
}

// bootLauncherAlive and bootKillTree are how a launcher that never registered its qemu is judged and ended; tests
// replace them.
var (
	bootLauncherAlive = func(p host.Process) bool { return p.Alive() }
	bootKillTree      = host.KillTree
)

func (m *Service) bootRegistry() *tempBootRegistry {
	key := ""
	if m.Root != nil {
		key = m.Root.Dir
	}
	tempBootsMu.Lock()
	defer tempBootsMu.Unlock()
	r := tempBoots[key]
	if r == nil {
		r = newTempBootRegistry()
		tempBoots[key] = r
	}
	return r
}

// rememberTemporary records b as the boot that browsing i may later have to shut down, replacing (and
// re-timing) an earlier record of the same instance.
func (m *Service) rememberTemporary(b startedBoot) {
	if !b.known() {
		return
	}
	if m.Root != nil {
		if err := os.MkdirAll(m.Root.AvdHome(), 0o755); err != nil {
			m.log().Debugf("game import: mkdir avd home: %v", err)
		} else if unlock, lockOK := m.lockTempBoot(b.index); lockOK {
			defer unlock()
			rec := b.toRecord(tempBootNow().Add(tempBootTimeout))
			if data, err := json.Marshal(rec); err != nil {
				m.log().Debugf("game import: marshal temp boot %d: %v", b.index, err)
			} else {
				tag := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
				if err := contract.WriteFileReplace(m.tempBootPath(b.index), data, tag); err != nil {
					m.log().Debugf("game import: write temp boot %d: %v", b.index, err)
				}
			}
		}
	}
	r := m.bootRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	m.clearInMemoryEntryLocked(r, b.index)
	e := &tempBoot{boot: b}
	r.entries[b.index] = e
	e.timer = tempBootAfter(tempBootTimeout, func() { m.expireTemporary(b.index, e) })
}

// expireTemporary is the idle timeout: nothing browsed or imported this boot for tempBootTimeout.
func (m *Service) expireTemporary(i int, e *tempBoot) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if b, ok := m.takeTemporary(i, e); ok {
		m.stopStarted(ctx, b)
	}
}

// takeTemporary removes the record of i (only when only is nil or the record itself) and returns its boot.
func (m *Service) takeTemporary(i int, only *tempBoot) (startedBoot, bool) {
	r := m.bootRegistry()
	if only != nil {
		r.mu.Lock()
		match := r.entries[i] == only
		r.mu.Unlock()
		if !match {
			return startedBoot{}, false
		}
	}
	if m.Root != nil {
		unlock, lockOK := m.lockTempBoot(i)
		defer unlock()
		if !lockOK {
			return startedBoot{}, false
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		e := r.entries[i]
		if e == nil || only != nil && e != only {
			return startedBoot{}, false
		}
		boot := e.boot
		m.clearInMemoryEntryLocked(r, i)
		path := m.tempBootPath(i)
		rec, valid, exists := readTempBootFile(path, i)
		if !valid {
			if exists {
				removeIfExists(path, m.log())
			}
			return startedBoot{}, false
		}
		if !sameStartedBoot(rec.toBoot(), boot) {
			if rec.expired(tempBootNow()) {
				removeIfExists(path, m.log())
			}
			return startedBoot{}, false
		}
		removeIfExists(path, m.log())
		return boot, true
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[i]
	if e == nil || only != nil && e != only {
		return startedBoot{}, false
	}
	m.clearInMemoryEntryLocked(r, i)
	return e.boot, true
}

// claimTemporary takes the browsing-started boot of i while it is still that boot: its qemu when the instance runs
// that very process, else the launcher it left before qemu registered, while that launcher is alive. A record that
// no longer matches is dropped: the user restarted the instance themselves.
func (m *Service) claimTemporary(i int) (startedBoot, bool) {
	return m.claimTemporaryMatch(i, nil)
}

// claimTemporaryMatch optionally requires the original boot identity. A failed
// browse must not consume a replacement record or one already taken by import.
func (m *Service) claimTemporaryMatch(i int, expected *startedBoot) (startedBoot, bool) {
	if m.Root == nil {
		q, running, err := m.qemuOf(i)
		if err != nil {
			return startedBoot{}, false
		}
		r := m.bootRegistry()
		r.mu.Lock()
		defer r.mu.Unlock()
		e := r.entries[i]
		if e == nil || expected != nil && !sameStartedBoot(e.boot, *expected) {
			return startedBoot{}, false
		}
		m.clearInMemoryEntryLocked(r, i)
		if !tempBootMatches(e.boot, q, running) {
			return startedBoot{}, false
		}
		return e.boot, true
	}

	unlock, lockOK := m.lockTempBoot(i)
	defer unlock()
	if !lockOK {
		return startedBoot{}, false
	}

	q, running, err := m.qemuOf(i)
	if err != nil {
		return startedBoot{}, false
	}

	r := m.bootRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()

	path := m.tempBootPath(i)
	rec, valid, exists := readTempBootFile(path, i)
	if expected != nil && (!valid || !sameStartedBoot(rec.toBoot(), *expected)) {
		return startedBoot{}, false
	}
	m.clearInMemoryEntryLocked(r, i)
	if !valid {
		if exists {
			removeIfExists(path, m.log())
		}
		return startedBoot{}, false
	}
	b := rec.toBoot()
	if !tempBootMatches(b, q, running) {
		removeIfExists(path, m.log())
		return startedBoot{}, false
	}
	removeIfExists(path, m.log())
	return b, true
}

// hasTemporary reports whether browsing started i and nothing has taken or ended that boot yet: the import that
// follows would shut it down. It only looks; the record stays.
func (m *Service) hasTemporary(i int) bool {
	if m.Root != nil {
		rec, valid, _ := readTempBootFile(m.tempBootPath(i), i)
		return valid && !rec.expired(tempBootNow())
	}
	r := m.bootRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[i] != nil
}

// startTemporary starts i for a browsing or import request and returns the boot this call launched. ok is false
// for a start that adopted a running instance or never launched one (it waited for another start's lock and was
// canceled): that boot is not this call's to shut down.
func (m *Service) startTemporary(ctx context.Context, i int, opt BootOptions) (startedBoot, bool, error) {
	res, err := startForImport(m, ctx, i, opt)
	if !res.Launched {
		return startedBoot{}, false, err
	}
	return startedBoot{index: i, qemu: res.Qemu, launcher: res.Launcher}, true, err
}

// stopStarted shuts b down, but only while the instance still runs that boot.
func (m *Service) stopStarted(ctx context.Context, b startedBoot) {
	if b.qemu.PID == 0 {
		m.stopLauncherStarted(ctx, b)
		return
	}
	q, running, err := m.qemuOf(b.index)
	if err != nil || !running || !b.names(q) {
		return
	}
	m.stopStartedQemu(ctx, b.index, q)
}

func (m *Service) stopStartedQemu(ctx context.Context, i int, q host.Process) {
	if err := stopForImport(m, ctx, i, q); err != nil {
		m.log().Warnf("临时启动的实例 %d 关闭失败：%v", i, err)
	}
}

// stopLauncherStarted: the start of this round returned before qemu registered. The launcher is still ours:
// wait for the qemu it starts (the registration has to name it) and stop that; if none appears by the timeout,
// end the launcher tree instead.
func (m *Service) stopLauncherStarted(ctx context.Context, b startedBoot) {
	if err := m.waitLauncherQemu(ctx, b, func(ctx context.Context, q host.Process) {
		m.stopStartedQemu(ctx, b.index, q)
	}); err != nil {
		m.log().Warnf("临时启动的实例 %d 的启动器（pid %d）结束失败：%v", b.index, b.launcher.PID, err)
	}
}

// waitLauncherQemu waits (bounded) for the qemu the launcher of b starts, and hands it to stop only when the
// registration names it as that launcher's child (startedBoot.names): never a stop of whatever runs as the
// instance now. A launcher that registers none is ended by its own tree after the wait; the returned error is
// that kill's. Whether stop ended the qemu is the stop's own to report.
func (m *Service) waitLauncherQemu(ctx context.Context, b startedBoot, stop func(context.Context, host.Process)) error {
	deadline := time.Now().Add(startingQemuWait)
	stopRegistered := func() bool {
		q, running, err := m.qemuOf(b.index)
		if err != nil || !running || !b.names(q) {
			return false
		}
		stop(ctx, q)
		return true
	}
	for {
		if stopRegistered() {
			return nil
		}
		if !bootLauncherAlive(b.launcher) {
			// The launcher may have started qemu and exited between the scan and the liveness check.
			stopRegistered()
			return nil
		}
		if time.Now().After(deadline) {
			return bootKillTree(b.launcher)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(startingQemuPoll):
		}
	}
}

// releaseTemporary shuts down the browsing-started boot of i, if it is still that boot.
func (m *Service) releaseTemporary(ctx context.Context, i int) {
	if b, ok := m.claimTemporary(i); ok {
		m.stopStarted(ctx, b)
	}
}

// cleanFailedBrowse also runs when the request was canceled. For CLI callers
// the process (and its timer) exits after returning the error, so finish now.
func (m *Service) cleanFailedBrowse(boot startedBoot, failure error) {
	if failure == nil || !boot.known() {
		return
	}
	if b, ok := m.claimTemporaryMatch(boot.index, &boot); ok {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		m.stopStarted(ctx, b)
	}
}

// EndSourceBrowse is the page's "browsing is over" (the dialog closed or another source was picked): an
// instance this process started just for browsing is shut down again. A source the user runs themselves
// has no record and is left alone.
func (m *Service) EndSourceBrowse(ctx context.Context, source gamesource.Source) {
	if source.Kind != "modavd" {
		return
	}
	m.releaseTemporary(ctx, source.Index)
}
