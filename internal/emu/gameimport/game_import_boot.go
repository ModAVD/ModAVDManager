// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

// A source instance started only to browse its apps or to import from it is ours to shut down again. What
// identifies that boot is the qemu's PID and creation time (host.Process), or the launcher identity in the
// setup marker before qemu registers. This file keeps that record between the browse request and the import
// (or the dialog's end), and only ever stops the very boot it recorded.

import (
	"context"
	"errors"
	"sync"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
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

// claimTemporary takes the browsing-started boot of i while it is still that boot: its qemu when the instance runs
// that very process, else the launcher it left before qemu registered, while that launcher is alive. A record that
// no longer matches is dropped: the user restarted the instance themselves.
func (m *Service) claimTemporary(i int) (startedBoot, bool) {
	q, running, err := m.qemuOf(i)
	if err != nil {
		return startedBoot{}, false
	}
	r := m.bootRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[i]
	if e == nil {
		return startedBoot{}, false
	}
	drop := func() (startedBoot, bool) {
		delete(r.entries, i)
		if e.timer != nil {
			e.timer.Stop()
		}
		return startedBoot{}, false
	}
	switch {
	case running:
		if !e.boot.names(q) {
			return drop()
		}
	case e.boot.qemu.PID != 0:
		// Its qemu was there and is gone: that boot is over.
		return drop()
	case !bootLauncherAlive(e.boot.launcher):
		return drop()
	}
	delete(r.entries, i)
	if e.timer != nil {
		e.timer.Stop()
	}
	return e.boot, true
}

// hasTemporary reports whether browsing started i and nothing has taken or ended that boot yet: the import that
// follows would shut it down. It only looks; the record stays.
func (m *Service) hasTemporary(i int) bool {
	r := m.bootRegistry()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[i] != nil
}

// startTemporary starts i for a browsing or import request and returns the boot this call launched. ok is false
// for a start that adopted a running instance or never launched one (it waited for another start's lock and was
// canceled): that boot is not this call's to shut down. Neither is one that adb refused, see contract.ErrADBRefused.
func (m *Service) startTemporary(ctx context.Context, i int, opt BootOptions) (startedBoot, bool, error) {
	res, err := startForImport(m, ctx, i, opt)
	if !res.Launched || errors.Is(err, contract.ErrADBRefused) {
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
		m.log().Warnf("为导入临时启动的实例 %d 未能关闭", i)
		m.log().Infof("%s", errs.LogText(err))
	}
}

// stopLauncherStarted: the start of this round returned before qemu registered. The launcher is still ours:
// wait for the qemu it starts (the registration has to name it) and stop that; if none appears by the timeout,
// end the launcher tree instead.
func (m *Service) stopLauncherStarted(ctx context.Context, b startedBoot) {
	if err := m.waitLauncherQemu(ctx, b, func(ctx context.Context, q host.Process) {
		m.stopStartedQemu(ctx, b.index, q)
	}); err != nil {
		m.log().Warnf("为导入临时启动的实例 %d 未能结束启动程序", b.index)
		m.log().Infof("launcher pid %d: %s", b.launcher.PID, errs.LogText(err))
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

// EndSourceBrowse is the page's "browsing is over" (the dialog closed or another source was picked): an
// instance this process started just for browsing is shut down again. A source the user runs themselves
// has no record and is left alone.
func (m *Service) EndSourceBrowse(ctx context.Context, source gamesource.Source) {
	if source.Kind != "modavd" {
		gamesource.ReleasePlayer(source)
		return
	}
	m.releaseTemporary(ctx, source.Index)
}
