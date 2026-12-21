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

// names requires the full PID + creation time of a recorded qemu. Before
// that identity is known, only a child of the recorded launcher qualifies.
func (b startedBoot) names(q host.Process) bool {
	if q.PID == 0 || q.Created == 0 {
		return false
	}
	if b.qemu.PID != 0 && b.qemu.Created != 0 {
		return b.qemu.PID == q.PID && b.qemu.Created == q.Created
	}
	return b.launcher.PID != 0 && b.launcher.Created != 0 && q.PPID == b.launcher.PID && q.Created >= b.launcher.Created
}

type tempBoot struct {
	verifiedChild host.Process
	durable       bool
	managed       bool
	target        bool
	boot          startedBoot
	timer         *time.Timer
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
var writeTempBoot = contract.WriteFileReplace

const tempBootLockWait = 5 * time.Second

type tempBootProc struct {
	PID     uint32 `json:"pid"`
	Created uint64 `json:"created"`
	PPID    uint32 `json:"ppid"`
}

type tempBootRecord struct {
	Index         int          `json:"index"`
	Qemu          tempBootProc `json:"qemu"`
	Launcher      tempBootProc `json:"launcher"`
	ExpiresUnix   int64        `json:"expires_unix"`
	Owner         tempBootProc `json:"owner,omitempty"`
	ImportTarget  bool         `json:"import_target,omitempty"`
	VerifiedChild tempBootProc `json:"verified_child,omitempty"`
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

func (m *Service) clearInMemoryEntryLocked(r *tempBootRegistry, i int) {
	if e := r.entries[i]; e != nil {
		delete(r.entries, i)
		if e.timer != nil {
			e.timer.Stop()
		}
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

// bootLauncherAlive verifies the PID and creation time together.
var bootLauncherAlive = func(p host.Process) bool { return p.Alive() }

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
	m.recordTemporary(b, false)
}

// The HTTP lease owns timing for a managed boot. The owner identity prevents a
// separate current CLI from consuming the live manager's record by index.
func (m *Service) recordTemporary(b startedBoot, managed bool) {
	m.recordTemporaryFor(b, managed, false)
}

func (m *Service) recordTemporaryFor(b startedBoot, managed, target bool) {
	if !b.known() {
		return
	}
	durable := false
	if m.Root != nil {
		if err := os.MkdirAll(m.Root.AvdHome(), 0o755); err != nil {
			m.log().Debugf("game import: mkdir avd home: %v", err)
		} else if unlock, lockOK := m.lockTempBoot(b.index); lockOK {
			defer unlock()
			rec := b.toRecord(tempBootNow().Add(tempBootTimeout))
			rec.ImportTarget = target
			if managed {
				if p, ok := host.FindProcess(uint32(os.Getpid())); ok {
					rec.Owner = tempBootProc{PID: p.PID, Created: p.Created}
				}
			}
			if data, err := json.Marshal(rec); err != nil {
				m.log().Debugf("game import: marshal temp boot %d: %v", b.index, err)
			} else {
				tag := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
				if err := writeTempBoot(m.tempBootPath(b.index), data, tag); err != nil {
					m.log().Debugf("game import: write temp boot %d: %v", b.index, err)
				} else {
					durable = true
				}
			}
		}
	}
	m.rememberTemporaryInMemory(b, host.Process{}, managed, target, durable)
}

func (m *Service) rememberTemporaryInMemory(b startedBoot, verifiedChild host.Process, managed, target, durable bool) {
	r := m.bootRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	m.clearInMemoryEntryLocked(r, b.index)
	e := &tempBoot{boot: b, durable: durable, managed: managed, target: target, verifiedChild: verifiedChild}
	r.entries[b.index] = e
	if !managed {
		e.timer = tempBootAfter(tempBootTimeout, func() { m.expireTemporary(b.index, e) })
	}
}

// adoptAbandonedManagerTemporary runs under the current manager's source
// lease, only after it accepted this source/target. It cannot take a CLI
// --keep-browse receipt, an uncertain child, or the user's replacement boot.
func (m *Service) adoptAbandonedManagerTemporary(i int, q host.Process) {
	m.adoptTemporaryBrowse(i, q, true)
}

// adoptTemporaryBrowse pins a prior browse receipt without consuming it.
// The caller holds the source lease. A manager recovers a departed manager's
// receipt; an admitted standalone import takes only an ownerless CLI browse.
func (m *Service) adoptTemporaryBrowse(i int, q host.Process, managed bool) startedBoot {
	if m.Root == nil || q.PID == 0 || q.Created == 0 {
		return startedBoot{}
	}
	unlock, ok := m.lockTempBoot(i)
	if !ok {
		return startedBoot{}
	}
	defer unlock()
	path := m.tempBootPath(i)
	rec, valid, _ := readTempBootFile(path, i)
	if !valid || rec.ImportTarget || rec.ownedByLiveManager() {
		return startedBoot{}
	}
	if managed {
		if rec.Owner.PID == 0 || rec.Owner.Created == 0 {
			return startedBoot{}
		}
	} else if rec.Owner.PID != 0 || rec.Owner.Created != 0 {
		return startedBoot{}
	}

	b := rec.toBoot()
	proven := b.qemu
	var verified host.Process
	if p := rec.VerifiedChild; p.PID != 0 && p.Created != 0 {
		verified = host.Process{PID: p.PID, Created: p.Created, PPID: p.PPID}
		proven = verified
	}
	writeReceipt := managed
	if proven.PID != 0 && proven.Created != 0 {
		if proven.PID != q.PID || proven.Created != q.Created {
			return startedBoot{}
		}
	} else {
		if !m.launcherProvesChild(b, q, bootLauncherAlive(b.launcher)) {
			return startedBoot{}
		}
		// Persist newly proven identity alongside the owner atomically.
		verified = q
		rec.VerifiedChild = tempBootProc{PID: q.PID, Created: q.Created, PPID: q.PPID}
		writeReceipt = true
	}
	if managed {
		p, known := host.FindProcess(uint32(os.Getpid()))
		if !known || p.Created == 0 {
			return startedBoot{}
		}
		rec.Owner = tempBootProc{PID: p.PID, Created: p.Created}
		rec.ExpiresUnix = tempBootNow().Add(tempBootTimeout).Unix()
	}
	var err error
	if writeReceipt {
		var data []byte
		data, err = json.Marshal(rec)
		if err == nil {
			tag := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
			err = writeTempBoot(path, data, tag)
		}
		if err != nil {
			m.log().Debugf("game import: keep recovered browsing boot %d in memory: %v", i, err)
		}
	}
	m.rememberTemporaryInMemory(b, verified, managed, false, err == nil)
	return b
}

// expireTemporary is the idle timeout: nothing browsed or imported this boot for tempBootTimeout.
func (m *Service) expireTemporary(i int, e *tempBoot) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	unlock, err := m.LockSourceBrowse(i)
	if err != nil {
		m.retryTemporary(i, &e.boot, e, err)
		return
	}
	defer unlock()
	if err := m.finishTemporary(ctx, i, &e.boot, e, cleanupOwned); err != nil {
		m.retryTemporary(i, &e.boot, e, err)
	}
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

// stopStarted shuts b down only while the instance still runs that exact boot.
func (m *Service) stopStarted(ctx context.Context, b startedBoot, retainChild func(host.Process) error) error {
	if b.qemu.PID == 0 || b.qemu.Created == 0 {
		if b.launcher.PID == 0 || b.launcher.Created == 0 {
			return errs.Newf(errs.NotReady, "无法确认临时启动的实例 %d 的进程身份", b.index)
		}
		return m.waitLauncherQemu(ctx, b, func(ctx context.Context, q host.Process) error {
			if err := retainChild(q); err != nil {
				return err
			}
			return stopForImport(m, ctx, b.index, q)
		})
	}
	q, running, err := m.qemuOf(b.index)
	if err != nil || !running {
		return err
	}
	if q.PID == 0 || q.PID == b.qemu.PID && q.Created == 0 {
		return errs.Newf(errs.NotReady, "无法确认临时启动的实例 %d 的进程身份", b.index)
	}
	if !b.names(q) {
		return nil
	}
	if err := retainChild(q); err != nil {
		return err
	}
	return stopForImport(m, ctx, b.index, q)
}

// launcherProvesChild requires an exact child and either the exact live
// launcher with matching parent PID, or a setup receipt naming both exact
// processes. An old or reused parent PID alone proves nothing.
func (m *Service) launcherProvesChild(b startedBoot, q host.Process, alive bool) bool {
	if b.launcher.PID == 0 || b.launcher.Created == 0 || q.PID == 0 || q.Created == 0 {
		return false
	}
	return b.names(q) && alive ||
		m.LauncherOwnsQemu != nil && m.LauncherOwnsQemu(b.index, b.launcher, q)
}

// waitLauncherQemu hands the stop function only the qemu named by this
// launcher, never a replacement. Scan or stop failures leave ownership intact.
func (m *Service) waitLauncherQemu(ctx context.Context, b startedBoot, stop func(context.Context, host.Process) error) error {
	deadline := time.Now().Add(startingQemuWait)
	for {
		q, running, err := m.qemuOf(b.index)
		if err != nil {
			return err
		}
		alive := bootLauncherAlive(b.launcher)
		if running && m.launcherProvesChild(b, q, alive) {
			return stop(ctx, q)
		}
		if running && b.names(q) {
			return errs.Newf(errs.NotReady, "无法确认临时启动的实例 %d 的子进程身份", b.index)
		}
		if running && (q.PID == 0 || q.PPID == 0 || q.PPID == b.launcher.PID && q.Created == 0) {
			return errs.Newf(errs.NotReady, "无法确认临时启动的实例 %d 的子进程身份", b.index)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			if !alive {
				return nil // after the registration grace, no matching process remains.
			}
			// Do not infer a process tree when no exact child has registered.
			// Keep the receipt and retry/report rather than risking PID reuse.
			return errs.Newf(errs.Timeout, "临时启动的实例 %d 尚未注册可确认的子进程", b.index)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(startingQemuPoll):
		}
	}
}

func (r tempBootRecord) ownedByLiveManager() bool {
	return r.Owner.PID != 0 && r.Owner.Created != 0 &&
		(host.Process{PID: r.Owner.PID, Created: r.Owner.Created}).Alive()
}

// LockSourceBrowse prevents a standalone CLI and a manager from borrowing
// the same local source while the other may be about to close it. The UI
// holds this for its entire (shared) lease; CLI operations hold it briefly.
func (m *Service) LockSourceBrowse(i int) (func(), error) {
	if m.Root == nil {
		return func() {}, nil
	}
	path := filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".browse.lock")
	lock, ok, err := host.TryLock(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.Newf(errs.Busy, "游戏源实例 %d 正在使用", i)
	}
	return lock.Unlock, nil
}

func (m *Service) lockDirectSourceBrowse(ctx context.Context, source gamesource.Source) (func(), error) {
	if source.Kind != "modavd" || sourceBrowseManaged(ctx) {
		return func() {}, nil
	}
	return m.LockSourceBrowse(source.Index)
}

type cleanupScope int

const (
	cleanupOwned cleanupScope = iota
	cleanupManagerBrowse
	cleanupImportTarget
)

// finishTemporary holds the marker lock until the stop is confirmed, so a
// failed/slow stop is retryable and cannot consume a replacement marker.
func (m *Service) finishTemporary(ctx context.Context, i int, expected *startedBoot, only *tempBoot, scope cleanupScope) error {
	r := m.bootRegistry()
	var path string
	var rec tempBootRecord
	var valid bool
	if m.Root != nil {
		path = m.tempBootPath(i)
		if _, err := os.Stat(m.Root.AvdHome()); !errors.Is(err, os.ErrNotExist) {
			unlock, ok := m.lockTempBoot(i)
			if !ok {
				return errs.Newf(errs.Busy, "临时启动的实例 %d 正忙", i)
			}
			defer unlock()
			rec, valid, _ = readTempBootFile(path, i)
		}
	}

	r.mu.Lock()
	e := r.entries[i]
	if only != nil && e != only {
		r.mu.Unlock()
		return nil
	}
	var b startedBoot
	switch {
	case e != nil && !e.durable:
		// A failed atomic write leaves the previous boot's marker in place.
		// Clean up our exact fresh boot without consuming that other receipt.
		b = e.boot
	case valid:
		b = rec.toBoot()
	case e != nil:
		b = e.boot
	default:
		r.mu.Unlock()
		return nil
	}
	onDisk := valid && sameStartedBoot(rec.toBoot(), b)
	inMemory := e != nil && sameStartedBoot(e.boot, b)
	liveOwner := onDisk && rec.ownedByLiveManager()
	isThisManager := liveOwner && rec.Owner.PID == uint32(os.Getpid())
	if expected != nil && !sameStartedBoot(b, *expected) ||
		liveOwner && (scope != cleanupManagerBrowse || !isThisManager) ||
		scope == cleanupManagerBrowse && !(isThisManager || inMemory && e.managed) ||
		scope == cleanupImportTarget && !(onDisk && rec.ImportTarget || inMemory && e.target) {
		r.mu.Unlock()
		return nil
	}
	effective := b
	if onDisk && rec.VerifiedChild.PID != 0 && rec.VerifiedChild.Created != 0 {
		p := rec.VerifiedChild
		effective.qemu = host.Process{PID: p.PID, Created: p.Created, PPID: p.PPID}
	}
	if inMemory && e.verifiedChild.PID != 0 && e.verifiedChild.Created != 0 {
		effective.qemu = e.verifiedChild
	}
	r.mu.Unlock()

	retainChild := func(q host.Process) error {
		if b.qemu.PID != 0 && b.qemu.Created != 0 || onDisk && rec.VerifiedChild.PID == q.PID && rec.VerifiedChild.Created == q.Created {
			return nil
		}
		// Once both identities were proven, a failed stop must not depend on
		// the launcher remaining alive until the next retry. Keep the owner
		// identity unchanged; capture the verified child alongside it.
		r.mu.Lock()
		if inMemory && r.entries[i] == e {
			e.verifiedChild = q
		} else if r.entries[i] == nil && onDisk {
			e = &tempBoot{boot: b, durable: true, managed: isThisManager, target: rec.ImportTarget, verifiedChild: q}
			r.entries[i] = e
			inMemory = true
		}
		r.mu.Unlock()
		if onDisk {
			rec.VerifiedChild = tempBootProc{PID: q.PID, Created: q.Created, PPID: q.PPID}
			data, err := json.Marshal(rec)
			if err == nil {
				tag := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
				err = writeTempBoot(path, data, tag)
			}
			if err != nil {
				// Retry persistence before stopping a durably marked launch.
				// Without that proof, a failed stop and manager exit could
				// leave the next process unable to identify the child.
				return errs.Wrap(errs.Internal, err, "无法保存已确认的临时启动子进程")
			}
		}
		return nil
	}
	if err := m.stopStarted(ctx, effective, retainChild); err != nil {
		return err
	}
	if onDisk {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// No marked boot remains, or it was successfully stopped. Remove only
	// this entry, not a different boot recorded while there was no file lock.
	r.mu.Lock()
	if inMemory && r.entries[i] == e {
		m.clearInMemoryEntryLocked(r, i)
	}
	r.mu.Unlock()

	return nil
}

func (m *Service) retryTemporary(i int, expected *startedBoot, only *tempBoot, failure error) {
	m.log().Warnf("临时启动的实例 %d 关闭失败：%v", i, failure)
	r := m.bootRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[i]
	if e == nil || only != nil && e != only || expected != nil && !sameStartedBoot(e.boot, *expected) {
		return
	}
	if e.timer != nil {
		e.timer.Stop()
	}
	e.timer = tempBootAfter(15*time.Second, func() { m.expireTemporary(i, e) })
}

func (m *Service) releaseTemporary(ctx context.Context, i int) error {
	scope := cleanupOwned
	if sourceBrowseManaged(ctx) {
		scope = cleanupManagerBrowse
	}
	return m.releaseTemporaryInScope(ctx, i, scope)
}

func (m *Service) releaseTemporaryInScope(ctx context.Context, i int, scope cleanupScope) error {
	err := m.finishTemporary(ctx, i, nil, nil, scope)
	if err != nil && scope != cleanupManagerBrowse {
		m.retryTemporary(i, nil, nil, err)
	}
	return err
}

// finishDirectBrowse ends only this call's boot on failure or when a
// standalone CLI did not request a persistent browse. It runs while that
// operation still holds its source lock, with a separate cleanup context.
func (m *Service) finishDirectBrowse(ctx context.Context, boot startedBoot, failure error) error {
	if !boot.known() || sourceBrowseManaged(ctx) || failure == nil && !EphemeralSourceBrowse(ctx) {
		return failure
	}
	cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := m.finishTemporary(cleanup, boot.index, &boot, nil, cleanupOwned); err != nil {
		m.retryTemporary(boot.index, &boot, nil, err)
		return errors.Join(failure, err)
	}
	return failure
}

type ephemeralSourceBrowseKey struct{}

func WithEphemeralSourceBrowse(ctx context.Context) context.Context {
	return context.WithValue(ctx, ephemeralSourceBrowseKey{}, true)
}

func EphemeralSourceBrowse(ctx context.Context) bool {
	v, _ := ctx.Value(ephemeralSourceBrowseKey{}).(bool)
	return v
}

type sourceBrowseContextKey struct{}

// WithManagedSourceBrowse says the HTTP manager holds the source lease across
// requests and calls EndSourceBrowse only after its last borrower leaves.
func WithManagedSourceBrowse(ctx context.Context) context.Context {
	return context.WithValue(ctx, sourceBrowseContextKey{}, true)
}

func sourceBrowseManaged(ctx context.Context) bool {
	managed, _ := ctx.Value(sourceBrowseContextKey{}).(bool)
	return managed
}

// EndSourceBrowse is the page's "browsing is over" (the dialog closed or another source was picked): an
// instance this process started just for browsing is shut down again. A source the user runs themselves
// has no record and is left alone.
func (m *Service) EndSourceBrowse(ctx context.Context, source gamesource.Source) error {
	if source.Kind != "modavd" {
		return nil
	}
	unlock, err := m.lockDirectSourceBrowse(ctx, source)
	if err != nil {
		return err
	}
	defer unlock()
	return m.releaseTemporary(ctx, source.Index)
}
