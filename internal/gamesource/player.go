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
	pidReported := false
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
		if ctx.Err() == nil && !pidReported {
			until = time.Now()
		}
		if p.enginePID != 0 {
			// MuMu can report a placeholder PID before the real Windows
			// process. Retry lookup without accepting a later replacement boot.
			pidReported = true
			created := i.engineCreated(p.enginePID)
			if created.IsZero() && !p.Ready {
				continue
			}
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
	offline bool
	unlock  func()
	gate    chan struct{}
	users   int
	boot    playerBoot
}

var playerUses = struct {
	sync.Mutex
	bySource map[Source]*playerUse
	// A page may list apps offline before a different page needs to
	// start this source. Dialogs outlive individual disk handles.
	dialogs map[Source]map[string]*playerDialog
}{bySource: make(map[Source]*playerUse), dialogs: make(map[Source]map[string]*playerDialog)}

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
func reservePlayer(key Source, offline bool, id string) (*playerUse, func(), error) {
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
	var dialog *playerDialog
	if id != "" {
		if playerUses.dialogs[key] == nil {
			playerUses.dialogs[key] = make(map[string]*playerDialog)
		}
		dialog = playerUses.dialogs[key][id]
		if dialog == nil {
			dialog = &playerDialog{}
			playerUses.dialogs[key][id] = dialog
		}
		dialog.active++
		if dialog.timer != nil {
			dialog.timer.Stop()
			dialog.timer = nil
		}
	}
	playerUses.Unlock()
	release := sync.OnceFunc(func() {
		playerUses.Lock()
		u.users--
		if dialog != nil && playerUses.dialogs[key][id] == dialog {
			dialog.active--
			if dialog.active == 0 {
				if dialog.held {
					idle(key, id, dialog)
				} else {
					removeDialog(key, id)
				}
			}
		}
		u.finish(key)
	})
	return u, release, nil
}

func (i installation) acquire(ctx context.Context, s Source, start bool) (Player, func(), error) {
	u, release, err := reservePlayer(playerKey(i, s), false, s.BrowseID)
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
	if s.BrowseID == "" || (s.Kind != "mumu" && s.Kind != "ldplayer") {
		return
	}
	i, err := locate(s)
	key := Source{Kind: s.Kind, Index: s.Index, Install: s.Install}
	if err == nil {
		key = playerKey(i, s)
	}
	browse(key, s.BrowseID, hold)
}

type playerDialog struct {
	active int
	held   bool
	timer  *time.Timer
}

func browse(key Source, id string, hold bool) {
	playerUses.Lock()
	if playerUses.dialogs[key][id] == nil {
		playerUses.Unlock()
		return
	}
	d := playerUses.dialogs[key][id]
	if hold {
		d.held = true
	} else {
		if d.timer != nil {
			d.timer.Stop()
		}
		removeDialog(key, id)
	}
	finishDialogChange(key)
}

func removeDialog(key Source, id string) {
	delete(playerUses.dialogs[key], id)
	if len(playerUses.dialogs[key]) == 0 {
		delete(playerUses.dialogs, key)
	}
}

func finishDialogChange(key Source) {
	if u := playerUses.bySource[key]; u != nil {
		u.finish(key)
	} else {
		playerUses.Unlock()
	}
}

func idle(key Source, id string, d *playerDialog) {
	var timer *time.Timer
	timer = time.AfterFunc(10*time.Minute, func() {
		playerUses.Lock()
		expire(key, id, timer)
	})
	d.timer = timer
}

func expire(key Source, id string, timer *time.Timer) {
	d := playerUses.dialogs[key][id]
	if d == nil || d.timer != timer {
		playerUses.Unlock()
		return
	}
	removeDialog(key, id)
	finishDialogChange(key)
}

// finish consumes the registry lock. Count shutdown as a user while it owns
// the gate; a new browse waits for it before polling the instance.
func (u *playerUse) finish(key Source) {
	defer playerUses.Unlock()
	if u.users != 0 || !u.offline && len(playerUses.dialogs[key]) != 0 {
		return
	}
	if u.boot.pid != 0 {
		u.users++
		u.gate <- struct{}{}
		playerUses.Unlock()
		u.boot.shutdown()
		u.boot = playerBoot{}
		playerUses.Lock()
		<-u.gate
		u.users--
	}
	if u.users == 0 && (u.offline || len(playerUses.dialogs[key]) == 0) {
		delete(playerUses.bySource, key)
		if u.unlock != nil {
			u.unlock()
		}
	}
}
