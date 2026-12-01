// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"bufio"
	"context"
	"regexp"
	"strings"
	"time"

	"modavd/internal/adb"
)

type displayRotation uint8

const (
	rotation0 displayRotation = iota
	rotation90
	rotation180
	rotation270
)

const (
	shotRotationWait  = 750 * time.Millisecond
	shotRotationIdle  = 12 * time.Second
	shotRotationRetry = 5 * time.Second
)

type shotRotation struct {
	ctx      context.Context
	cancel   context.CancelFunc
	ready    chan struct{}
	expiry   *time.Timer
	lastUsed time.Time
	angle    displayRotation
	known    bool
}

type shotRotationSample struct {
	angle    displayRotation
	revision uint64
}

func (s *server) currentShotRotation(e *shotEntry) (shotRotationSample, bool) {
	s.shots.mu.Lock()
	defer s.shots.mu.Unlock()
	r := e.rotation
	if r == nil || !r.known || r.ctx.Err() != nil {
		return shotRotationSample{}, false
	}
	r.lastUsed = time.Now()
	return shotRotationSample{angle: r.angle, revision: e.rotationRevision}, true
}

func (s *server) rotationForFrame(ctx context.Context, i int, e *shotEntry) (shotRotationSample, bool) {
	if s.readDisplayRotation == nil {
		return shotRotationSample{}, false
	}
	s.shots.mu.Lock()
	now := time.Now()
	if s.shots.by[i] != e || s.ctx.Err() != nil || now.Before(e.rotationRetry) {
		s.shots.mu.Unlock()
		return shotRotationSample{}, false
	}
	r := e.rotation
	if r == nil {
		watchCtx, cancel := context.WithCancel(s.ctx)
		r = &shotRotation{ctx: watchCtx, cancel: cancel, ready: make(chan struct{}), lastUsed: now}
		e.rotation = r
		r.expiry = time.AfterFunc(shotRotationWait, func() { s.expireShotRotation(i, e, r) })
		go s.runShotRotation(i, e, r)
	}
	r.lastUsed = now
	if r.known && r.ctx.Err() == nil {
		sample := shotRotationSample{angle: r.angle, revision: e.rotationRevision}
		s.shots.mu.Unlock()
		return sample, true
	}
	s.shots.mu.Unlock()

	select {
	case <-r.ready:
	case <-r.ctx.Done():
		return shotRotationSample{}, false
	case <-ctx.Done():
		return shotRotationSample{}, false
	}
	s.shots.mu.Lock()
	defer s.shots.mu.Unlock()
	if s.shots.by[i] != e || e.rotation != r || r.ctx.Err() != nil {
		return shotRotationSample{}, false
	}
	return shotRotationSample{angle: r.angle, revision: e.rotationRevision}, r.known
}

func (s *server) expireShotRotation(i int, e *shotEntry, r *shotRotation) {
	s.shots.mu.Lock()
	defer s.shots.mu.Unlock()
	if s.shots.by[i] != e || e.rotation != r || r.ctx.Err() != nil {
		return
	}
	if remaining := time.Until(r.lastUsed.Add(shotRotationIdle)); r.known && remaining > 0 {
		r.expiry.Reset(remaining)
		return
	}
	r.cancel()
}

func (s *server) runShotRotation(i int, e *shotEntry, r *shotRotation) {
	defer func() {
		s.shots.mu.Lock()
		defer s.shots.mu.Unlock()
		r.expiry.Stop()
		r.cancel()
		if s.shots.by[i] != e || e.rotation != r {
			return
		}
		e.rotation = nil
		if !r.known {
			e.rotationRetry = time.Now().Add(shotRotationRetry)
		}
		if r.known {
			e.invalidateShotRotation()
		}
	}()

	s.readDisplayRotation(r.ctx, s.root.AdbServerPort(), s.mgr.Serial(i), func(angle displayRotation) {
		s.shots.mu.Lock()
		defer s.shots.mu.Unlock()
		if s.shots.by[i] != e || e.rotation != r || r.ctx.Err() != nil {
			return
		}
		if r.known && r.angle != angle {
			e.invalidateShotRotation()
		}
		if !r.known {
			close(r.ready)
		}
		r.angle, r.known = angle, true
	})
}

func (e *shotEntry) invalidateShotRotation() {
	e.rotationRevision++
	if e.src == shotSourceShm {
		e.data = nil
	}
}

// Read events beginning just before the snapshot so a switch during dumpsys is visible.
const shotRotationCommand = `since=$(date +%s.%N) || exit 1; ` +
	`dumpsys input | sed -n '/^[[:space:]]*Viewport INTERNAL: displayId=0,/p'; ` +
	`exec logcat -b system --uid=1000 -v raw -T "$since" ` +
	`-e '^Override config changes=.* for displayId=0$' WindowManager:I '*:S'`

var (
	shotRotationSnapshot = regexp.MustCompile(`^Viewport INTERNAL: displayId=0, .* orientation=([0-3]),`)
	shotRotationEvent    = regexp.MustCompile(`^Override config changes=.* mDisplayRotation=ROTATION_(0|90|180|270) .* for displayId=0$`)
)

func watchDisplayRotation(ctx context.Context, port int, serial string, publish func(displayRotation)) {
	shell, err := adb.OpenBinaryShell(ctx, port, serial, shotRotationCommand)
	if err != nil {
		return
	}
	defer shell.Close()
	lines := bufio.NewScanner(shell)
	for lines.Scan() {
		if angle, ok := parseShotRotation(lines.Text()); ok {
			publish(angle)
		}
	}
}

func parseShotRotation(line string) (displayRotation, bool) {
	line = strings.TrimSpace(line)
	if match := shotRotationSnapshot.FindStringSubmatch(line); match != nil {
		return displayRotation(match[1][0] - '0'), true
	}
	if match := shotRotationEvent.FindStringSubmatch(line); match != nil {
		switch match[1] {
		case "0":
			return rotation0, true
		case "90":
			return rotation90, true
		case "180":
			return rotation180, true
		case "270":
			return rotation270, true
		}
	}
	return rotation0, false
}
