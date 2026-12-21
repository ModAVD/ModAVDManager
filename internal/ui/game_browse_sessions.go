// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
)

const (
	sourceBrowseIdle        = 10 * time.Minute
	sourceBrowseRetry       = 15 * time.Second
	sourceBrowseLimit       = 1024
	sourceBrowseClosedLimit = 2048
	sourceBrowseTicketLimit = sourceBrowseLimit + sourceBrowseClosedLimit
)

var sourceBrowseID = regexp.MustCompile("^[A-Za-z0-9_-]{0,64}$")

type browseKey struct {
	index int
	id    string
}

type browseTicket struct {
	timer   *time.Timer
	closed  bool
	ready   bool
	pending int
}

type sourceBorrowers struct {
	browsers   int
	operations int
	closing    bool
	retry      *time.Timer
	unlock     func()
	drained    chan struct{}
}

type sourceBrowses struct {
	mu            sync.Mutex
	stopping      bool
	live          int
	blockNewUntil time.Time
	tickets       map[browseKey]*browseTicket
	sources       map[int]*sourceBorrowers
}

// openSourceBrowse registers the dialog before startup, not after the HTTP
// reply. Independently hold a reference for every running request.
func (s *server) openSourceBrowse(src gamesource.Source, id string) (func(bool) error, error) {
	if src.Kind != "modavd" {
		return func(bool) error { return nil }, nil
	}

	b := &s.browses
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopping {
		return nil, errs.New(errs.Canceled, "管理器正在退出")
	}
	key := browseKey{src.Index, id}
	t := b.tickets[key]
	if t != nil && t.closed {
		return nil, errs.New(errs.Canceled, "浏览会话已关闭")
	}
	if t == nil && (b.live >= sourceBrowseLimit || len(b.tickets) >= sourceBrowseTicketLimit || time.Now().Before(b.blockNewUntil)) {
		return nil, errs.New(errs.Busy, "游戏浏览会话过多，请稍后重试")
	}
	u, err := s.acquireSourceBrowse(src.Index)
	if err != nil {
		return nil, err
	}
	if t == nil {
		t = &browseTicket{}
		if b.tickets == nil {
			b.tickets = make(map[browseKey]*browseTicket)
		}
		b.tickets[key] = t
		b.live++
		u.browsers++
	}
	t.pending++
	s.refreshSourceBrowse(src, key, t)

	return func(ok bool) error {
		b.mu.Lock()
		t.pending--
		if !t.closed {
			if ok {
				t.ready = true
				s.refreshSourceBrowse(src, key, t)
			} else if !t.ready && t.pending == 0 {
				s.closeBrowseTicket(src, key, t)
			}
		}
		u.operations--
		closeNow := b.wantClose(u)
		b.mu.Unlock()
		if closeNow {
			return s.stopSourceBrowse(src, u)
		}
		return nil
	}, nil
}

// acquire and wantClose require the caller to hold mu. No new source user
// can start while its last release is in the middle of a stop.
func (s *server) acquireSourceBrowse(index int) (*sourceBorrowers, error) {
	b := &s.browses
	if b.stopping {
		return nil, errs.New(errs.Canceled, "管理器正在退出")
	}
	if b.sources == nil {
		b.sources = make(map[int]*sourceBorrowers)
	}
	u := b.sources[index]
	if u == nil {
		unlock := func() {}
		if m, ok := s.mgr.(interface{ LockGameBrowseSource(int) (func(), error) }); ok {
			var err error
			unlock, err = m.LockGameBrowseSource(index)
			if err != nil {
				return nil, err
			}
		}
		u = &sourceBorrowers{unlock: unlock, drained: make(chan struct{})}
		b.sources[index] = u
	}
	if u.closing {
		return nil, errs.New(errs.Busy, "游戏源仍在关闭，请稍后重试")
	}
	if u.retry != nil {
		u.retry.Stop()
		u.retry = nil
	}
	u.operations++
	return u, nil
}

func (b *sourceBrowses) wantClose(u *sourceBorrowers) bool {
	if u == nil || u.closing || u.operations != 0 || u.browsers != 0 {
		return false
	}
	if u.retry != nil {
		u.retry.Stop()
		u.retry = nil
	}
	u.closing = true
	return true
}

func (s *server) refreshSourceBrowse(src gamesource.Source, key browseKey, t *browseTicket) {
	b := &s.browses
	if t.timer != nil {
		t.timer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(sourceBrowseIdle, func() {
		b.mu.Lock()
		if b.tickets[key] != t || t.timer != timer {
			b.mu.Unlock()
			return
		}
		if t.closed {
			delete(b.tickets, key)
			b.mu.Unlock()
			return
		}
		s.closeBrowseTicket(src, key, t)
		u := b.sources[src.Index]
		closeNow := b.wantClose(u)
		b.mu.Unlock()
		if closeNow {
			_ = s.stopSourceBrowse(src, u)
		}
	})
	t.timer = timer
}

func (s *server) closeBrowseTicket(src gamesource.Source, key browseKey, t *browseTicket) {
	if !t.closed {
		t.closed = true
		s.browses.live--
		if u := s.browses.sources[src.Index]; u != nil {
			u.browsers--
		}
	}
	// A delayed browse cannot revive an already closed unique token. The
	// empty legacy token is reusable for callers that don't supply IDs.
	if key.id == "" || s.browses.stopping {
		if t.timer != nil {
			t.timer.Stop()
		}
		delete(s.browses.tickets, key)
		return
	}
	s.refreshSourceBrowse(src, key, t)
}

func (s *server) endSourceBrowse(src gamesource.Source, id string) error {
	if src.Kind != "modavd" {
		return nil
	}
	b := &s.browses
	b.mu.Lock()
	key := browseKey{src.Index, id}
	if t := b.tickets[key]; t != nil {
		if !t.closed {
			s.closeBrowseTicket(src, key, t)
		}
	} else if id != "" && !b.stopping {
		if len(b.tickets)-b.live >= sourceBrowseClosedLimit || len(b.tickets) >= sourceBrowseTicketLimit {
			// No space for another early close tombstone. Fail closed:
			// new registrations cannot revive it during the same TTL.
			b.blockNewUntil = time.Now().Add(sourceBrowseIdle)
			b.mu.Unlock()
			return nil
		}
		// Close can overtake the request that has not registered yet.
		t := &browseTicket{closed: true}
		if b.tickets == nil {
			b.tickets = make(map[browseKey]*browseTicket)
		}
		b.tickets[key] = t
		s.refreshSourceBrowse(src, key, t)
	}
	u := b.sources[src.Index]
	closeNow := b.wantClose(u)
	b.mu.Unlock()
	if closeNow {
		return s.stopSourceBrowse(src, u)
	}
	return nil
}

// consumeImportBrowse requires the job's source ref to be held. Admission
// consumes only an existing ticket; an unknown token never allocates a
// tombstone or makes an accepted job fail before it starts.
func (s *server) consumeImportBrowse(src gamesource.Source, id string) {
	b := &s.browses
	b.mu.Lock()
	defer b.mu.Unlock()
	key := browseKey{src.Index, id}
	if t := b.tickets[key]; t != nil && !t.closed {
		s.closeBrowseTicket(src, key, t)
	}
}

// A job borrows the source before HTTP admission, not after the client has
// received its acknowledgement. A canceled response or dialog is safe.
func (s *server) holdImportSource(src gamesource.Source) (func() error, error) {
	if src.Kind != "modavd" {
		return func() error { return nil }, nil
	}
	b := &s.browses
	b.mu.Lock()
	u, err := s.acquireSourceBrowse(src.Index)
	b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return func() error {
		b.mu.Lock()
		u.operations--
		closeNow := b.wantClose(u)
		b.mu.Unlock()
		if closeNow {
			return s.stopSourceBrowse(src, u)
		}
		return nil
	}, nil
}

func (s *server) stopSourceBrowse(src gamesource.Source, u *sourceBorrowers) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	err := s.mgr.EndSourceBrowse(emu.WithManagedSourceBrowse(ctx), src)
	cancel()
	b := &s.browses
	b.mu.Lock()
	defer b.mu.Unlock()
	u.closing = false
	if err == nil || b.stopping {
		delete(b.sources, src.Index)
		u.unlock()
		close(u.drained)
		if err == nil {
			return nil
		}
	}
	s.log.Warnf("游戏源实例 %d 关闭失败：%v", src.Index, err)
	if !b.stopping {
		var timer *time.Timer
		timer = time.AfterFunc(sourceBrowseRetry, func() {
			b.mu.Lock()
			closeNow := u.retry == timer && b.wantClose(u)
			b.mu.Unlock()
			if closeNow {
				_ = s.stopSourceBrowse(src, u)
			}
		})
		u.retry = timer
	}
	return errs.Wrap(errs.Internal, err, "无法关闭临时启动的游戏源")
}

// On orderly shutdown, no dialog remains. In-flight requests/jobs still
// release their own references; never shut down a boot they're using.
func (s *server) closeSourceBrowses() {
	// The updater gives this process at most 60 seconds to exit in total.
	s.closeSourceBrowsesWithin(30 * time.Second)
}

func (s *server) closeSourceBrowsesWithin(limit time.Duration) {
	b := &s.browses
	b.mu.Lock()
	b.stopping = true
	for k, t := range b.tickets {
		s.closeBrowseTicket(gamesource.Source{Kind: "modavd", Index: k.index}, k, t)
	}
	todo := make(map[int]*sourceBorrowers)
	var draining []<-chan struct{}
	for i, u := range b.sources {
		draining = append(draining, u.drained)
		if b.wantClose(u) {
			todo[i] = u
		}
	}
	b.mu.Unlock()
	for i, u := range todo {
		go func() {
			_ = s.stopSourceBrowse(gamesource.Source{Kind: "modavd", Index: i}, u)
		}()
	}
	// Shutdown may overtake a browse or an already running cleanup. Give
	// their independent cleanup a chance to finish, retaining the durable
	// marker if a forced exit interrupts the wait.
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	for _, done := range draining {
		select {
		case <-done:
		case <-ctx.Done():
			s.log.Warnf("管理器退出时仍有游戏源未关闭")
			return
		}
	}
}

func combineBrowseErrors(main, cleanup error) error {
	if main == nil {
		return cleanup
	}
	if cleanup == nil {
		return main
	}
	e := *errs.As(main)
	e.Cause = errors.Join(main, cleanup)
	if e.Advice == "" {
		e.Advice = cleanup.Error()
	} else {
		e.Advice += " " + cleanup.Error()
	}
	return &e
}
