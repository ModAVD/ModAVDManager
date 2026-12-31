// SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"modavd/internal/errs"
)

// Browsing, estimation and importing share a vendor process. Never issue a
// shutdown by index alone: the user could have restarted the same instance.
type playerBoot struct {
	install installation
	source  Source
	started time.Time
	pid     uint32
	created time.Time
}

// Finish a dispatched launch and identify its boot even when the client
// disconnects. Never look for a new PID during the longer Android startup.
func (u *playerUse) launchAndObserve(ctx context.Context, i installation, s Source) (Player, error) {
	u.boot = playerBoot{}
	dispatch, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	started := time.Now()
	err := i.launch(dispatch, s.Index)
	cancel()
	if err != nil {
		return Player{}, err
	}

	ack := time.Now()
	check, stop := context.WithDeadline(context.Background(), ack.Add(5*time.Second))
	defer stop()
	// LDPlayer can still report off for the first few polls. Once
	// startup is visible, a stopped row means this boot has ended.
	seenRunning := false
	// A disconnected caller may still have a dispatched boot. Retry its
	// lookup, but never move the birth cutoff forward after cancellation.
	until := ack
	var p Player
	for {
		select {
		case <-check.Done():
			return p, err
		case <-time.After(250 * time.Millisecond):
		}
		p, err = i.player(check, s)
		if err != nil {
			if p.Error != 0 || errs.CodeOf(err) == errs.NotFound {
				return Player{}, err
			}
			continue
		}
		if p.launchFailed {
			return Player{}, errs.New(errs.LaunchFailed, "源模拟器未能完成操作")
		}
		if !p.Running && !p.Ready && !p.unknownState {
			if seenRunning {
				return Player{}, errs.New(errs.LaunchFailed, "源模拟器未能完成操作")
			}
			continue
		}
		seenRunning = p.Running
		if !p.Running || check.Err() != nil {
			return p, nil
		}
		if ctx.Err() == nil {
			until = time.Now()
		}
		if p.enginePID != 0 {
			created := i.engineCreated(p.enginePID)
			if !created.Before(started) && !created.After(until) && check.Err() == nil {
				u.boot = playerBoot{install: i, source: s, started: started, pid: p.enginePID, created: created}
			}
			return p, nil
		}
		if p.Ready {
			return p, nil
		}
	}
}

func (b playerBoot) matches(p Player) bool {
	return p.Running && !p.launchFailed && p.enginePID != 0 && p.enginePID == b.pid &&
		!b.created.Before(b.started) && b.install.engineCreated(p.enginePID).Equal(b.created)
}

func (b playerBoot) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := b.install.player(ctx, b.source)
	if err != nil || !b.matches(p) {
		return
	}
	index := strconv.Itoa(p.Index)
	if b.install.kind == "ldplayer" {
		_, _ = b.install.command(ctx, "quit", "--index", index)
	} else {
		_, _ = b.install.command(ctx, "control", "-v", index, "shutdown")
	}
}

// One gate per installation and index. Never hold the registry lock while
// waiting for a vendor command, even on cancellation.
type playerUse struct {
	offline    bool
	unlock     func()
	gate       chan struct{}
	users      int
	timer      *time.Timer
	generation uint64
	ended      bool
	boot       playerBoot
}

var playerUses = struct {
	sync.Mutex
	bySource map[Source]*playerUse
}{bySource: make(map[Source]*playerUse)}

func playerKey(i installation, s Source) Source {
	// Both MuMu control directories address the same VMs. An alternate
	// LDPlayer data folder does not change what launch --index controls.
	root := i.keymapInstallPath()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return Source{Kind: s.Kind, Index: s.Index, Install: keymapID(strings.ToLower(longInstallPath(root)))}
}

// AcquirePlayer shares a running player until the last release. Only an
// explicit browse or import may pass start=true. The caller releases on every exit.
func AcquirePlayer(ctx context.Context, s Source, start bool, created func(uint32) time.Time) (Player, func(), error) {
	if !s.Valid() {
		return Player{}, nil, errs.New(errs.InvalidArgument, "请选择源模拟器和实例")
	}
	i, err := locate(s)
	if err != nil {
		return Player{}, nil, err
	}
	i.engineCreated = created
	return i.acquire(ctx, s, start)
}

// A process may share a source between readers in the same mode. An ADB
// launch must wait for all stable disk handles to close, even across processes.
func reservePlayer(key Source, offline bool) (*playerUse, func(), error) {
	playerUses.Lock()
	u := playerUses.bySource[key]
	if u == nil {
		unlock, err := lockPlayer(key)
		if err != nil {
			playerUses.Unlock()
			return nil, nil, err
		}
		u = &playerUse{gate: make(chan struct{}, 1), unlock: unlock, offline: offline}
		playerUses.bySource[key] = u
	} else if u.offline != offline {
		playerUses.Unlock()
		return nil, nil, errs.Newf(errs.Busy, "源模拟器实例 %d 正被其他导入操作使用，请稍后重试", key.Index)
	}
	u.users++
	if u.timer != nil {
		u.hold(key)
	}
	playerUses.Unlock()
	release := sync.OnceFunc(func() {
		playerUses.Lock()
		u.users--
		u.finish(key)
	})
	return u, release, nil
}

func (i installation) acquire(ctx context.Context, s Source, start bool) (Player, func(), error) {
	u, release, err := reservePlayer(playerKey(i, s), false)
	if err != nil {
		return Player{}, nil, err
	}
	select {
	case u.gate <- struct{}{}:
	case <-ctx.Done():
		release()
		return Player{}, nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
	}
	p, err := i.waitReady(ctx, s, start, u)
	<-u.gate
	if err != nil {
		release()
		return Player{}, nil, err
	}
	return p, release, nil
}

// HoldPlayer keeps the player between dialog requests until ReleasePlayer
// or ten minutes of inactivity. Active requests retain their own references.
func HoldPlayer(s Source)    { setBrowsing(s, true) }
func ReleasePlayer(s Source) { setBrowsing(s, false) }

func setBrowsing(s Source, hold bool) {
	if s.Kind != "mumu" && s.Kind != "ldplayer" {
		return
	}
	i, err := locate(s)
	key := Source{Kind: s.Kind, Index: s.Index, Install: s.Install}
	if err == nil {
		key = playerKey(i, s)
	}
	browse(key, hold)
}

func browse(key Source, hold bool) {
	playerUses.Lock()
	u := playerUses.bySource[key]
	if u == nil {
		playerUses.Unlock()
		return
	}
	if !hold {
		// A late successful listing must not resurrect a closed dialog.
		u.ended = true
		if u.timer != nil {
			u.timer.Stop()
			u.timer = nil
		}
	} else if u.users != 0 && !u.ended {
		u.hold(key)
	}
	u.finish(key)
}

func (u *playerUse) hold(key Source) {
	if u.timer != nil {
		u.timer.Stop()
	}
	u.generation++
	generation := u.generation
	u.timer = time.AfterFunc(10*time.Minute, func() { u.expire(key, generation) })
}

func (u *playerUse) expire(key Source, generation uint64) {
	playerUses.Lock()
	if u.timer == nil || u.generation != generation || playerUses.bySource[key] != u {
		playerUses.Unlock()
		return
	}
	u.timer = nil
	u.finish(key)
}

// finish consumes the registry lock. Count shutdown as a user while it owns
// the gate; a new browse waits for it before polling the instance.
func (u *playerUse) finish(key Source) {
	defer playerUses.Unlock()
	if u.users != 0 || u.timer != nil {
		return
	}
	if u.boot.pid != 0 {
		u.ended = true
		u.users++
		u.gate <- struct{}{}
		playerUses.Unlock()
		u.boot.shutdown()
		u.boot = playerBoot{}
		playerUses.Lock()
		<-u.gate
		u.ended = false
		u.users--
	}
	if u.users == 0 && u.timer == nil {
		delete(playerUses.bySource, key)
		if u.unlock != nil {
			u.unlock()
		}
	}
}
