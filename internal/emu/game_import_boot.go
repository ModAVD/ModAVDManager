// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

// A source instance started only to browse its apps or to import from it is ours to shut down again. What
// identifies that boot is the qemu's PID and creation time (host.Process), or the launcher identity in the
// setup marker before qemu registers. This file keeps that record between the browse request and the import
// (or the dialog's end), and only ever stops the very boot it recorded.

import (
	"context"
	"sync"
	"time"

	"modavd/internal/gamesource"
	"modavd/internal/host"
)

// startedBoot is one boot this process launched: how to recognize it later.
type startedBoot struct {
	index  int
	qemu   host.Process // the qemu the start launched, when its result named it
	marker setupMarker  // else the identity the setup marker recorded (qemu, or the launcher before qemu)
}

func (b startedBoot) known() bool {
	return b.qemu.PID != 0 || b.marker.QemuPID != 0 || b.marker.EmulatorPID != 0
}

// names: q is the process of this boot. differentBootProcess is the same judgement Stop uses for one boot.
func (b startedBoot) names(q host.Process) bool {
	if b.qemu.PID != 0 {
		return !differentBootProcess(b.qemu, q)
	}
	return b.marker.matches(q)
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

// startForImport and stopForImport are Start and Stop for the temporary boots; tests replace them.
var startForImport = (*Manager).Start
var stopForImport = (*Manager).Stop

func (m *Manager) bootRegistry() *tempBootRegistry {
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
func (m *Manager) rememberTemporary(b startedBoot) {
	if !b.known() {
		return
	}
	r := m.bootRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	if old := r.entries[b.index]; old != nil && old.timer != nil {
		old.timer.Stop()
	}
	e := &tempBoot{boot: b}
	r.entries[b.index] = e
	e.timer = tempBootAfter(tempBootTimeout, func() { m.expireTemporary(b.index, e) })
}

// expireTemporary is the idle timeout: nothing browsed or imported this boot for tempBootTimeout.
func (m *Manager) expireTemporary(i int, e *tempBoot) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if b, ok := m.takeTemporary(i, e); ok {
		m.stopStarted(ctx, b)
	}
}

// takeTemporary removes the record of i (only when only is nil or the record itself) and returns its boot.
func (m *Manager) takeTemporary(i int, only *tempBoot) (startedBoot, bool) {
	r := m.bootRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[i]
	if e == nil || only != nil && e != only {
		return startedBoot{}, false
	}
	delete(r.entries, i)
	if e.timer != nil {
		e.timer.Stop()
	}
	return e.boot, true
}

// claimTemporary takes the browsing-started boot of i when the instance still runs that very boot. A record
// that no longer matches the running process is dropped: the user restarted the instance themselves.
func (m *Manager) claimTemporary(i int) (startedBoot, bool) {
	q, running, err := m.qemuOf(i)
	if err != nil || !running {
		m.takeTemporary(i, nil)
		return startedBoot{}, false
	}
	r := m.bootRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[i]
	if e == nil {
		return startedBoot{}, false
	}
	if !e.boot.names(q) {
		delete(r.entries, i)
		if e.timer != nil {
			e.timer.Stop()
		}
		return startedBoot{}, false
	}
	delete(r.entries, i)
	if e.timer != nil {
		e.timer.Stop()
	}
	return e.boot, true
}

// startTemporary starts i and remembers the boot it launched. An instance that was already running (an
// adopt) is not remembered: it is not ours.
func (m *Manager) startTemporary(ctx context.Context, i int, opt StartOptions) error {
	res, err := startForImport(m, ctx, i, opt)
	if res != nil && !res.Launched {
		return err
	}
	b := startedBoot{index: i}
	if res != nil {
		b.qemu = res.qemu
	}
	if b.qemu.PID == 0 {
		// A canceled start returns no result although the emulator may be up: the marker of this round
		// names it (qemu, or the launcher until qemu registers).
		if mk, ok := m.readSetupMarker(i); ok {
			b.marker = mk
		}
	}
	m.rememberTemporary(b)
	return err
}

// stopStarted shuts b down, but only while the instance still runs that boot.
func (m *Manager) stopStarted(ctx context.Context, b startedBoot) {
	q, running, err := m.qemuOf(b.index)
	if err != nil || !running || !b.names(q) {
		return
	}
	if _, err := stopForImport(m, ctx, b.index, StopOptions{expect: &q}); err != nil {
		m.Log.Warnf("临时启动的实例 %d 关闭失败：%v", b.index, err)
	}
}

// ownTemporary takes the record of a boot this call just started, trusting the start itself rather than the
// process scan: the record must not stay in the registry where the idle timer could end it during a long import.
func (m *Manager) ownTemporary(i int) (startedBoot, bool) {
	if b, ok := m.claimTemporary(i); ok {
		return b, true
	}
	return m.takeTemporary(i, nil)
}

// releaseTemporary shuts down the browsing-started boot of i, if it is still that boot.
func (m *Manager) releaseTemporary(ctx context.Context, i int) {
	if b, ok := m.claimTemporary(i); ok {
		m.stopStarted(ctx, b)
	}
}

// EndSourceBrowse is the page's "browsing is over" (the dialog closed or another source was picked): an
// instance this process started just for browsing is shut down again. A source the user runs themselves
// has no record and is left alone.
func (m *Manager) EndSourceBrowse(ctx context.Context, source gamesource.Source) {
	if source.Kind != "modavd" {
		return
	}
	m.releaseTemporary(ctx, source.Index)
}
