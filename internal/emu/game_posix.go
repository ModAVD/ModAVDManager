//go:build (darwin && arm64 && cgo) || (linux && amd64)

package emu

import (
	"context"
	"sync"

	"modavd/internal/errs"
	"modavd/internal/posix/game"
)

const GameSessionsSupported = true

// Keep the ordinary start and install locks scoped to their own operations.
// Two play requests must not race to foreground different apps on one guest.
// After presentation the optional watcher is read-only.
func (m *Manager) startGame(ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
	lock, ok, err := m.tryOperationLock(i, "game")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.Newf(errs.Busy, "实例 %d 正在启动另一个游戏", i)
	}
	path, show := holdGameWindow()
	release := sync.OnceFunc(func() { show(); lock.Unlock() })
	defer release()

	opt.gameGate = path
	res, err := startBootedStep(m, ctx, i, opt)
	if err != nil || res == nil {
		return res, err
	}
	q := res.qemu
	if q.PID == 0 || q.Created == 0 || !q.Alive() || !isUUID(res.gameBootID) {
		return nil, errs.Newf(errs.LaunchFailed, "无法确认实例 %d 仍是这次启动的模拟器", i)
	}
	guest := appGuestOf(m, i)
	g := game.Session{BootID: res.gameBootID, Alive: q.Alive, Shell: guest.Shell}
	guest.Shell = g.LaunchShell
	launcher := m.appLauncher()
	launcher.GuestOf = func(int) appGuest { return guest }
	res.App = launcher.OpenApp(ctx, i, *opt.Launch)
	if !res.App.OK {
		return res, nil
	}

	session := g.AwaitWindow(ctx, *opt.Launch)
	if !res.Launched && session.End == "" && session.Window != "unavailable" && ctx.Err() == nil {
		activateGameWindow(q)
	}
	release()
	if opt.WaitGame && session.End == "" {
		session.End = g.WaitExit(ctx, *opt.Launch)
	}
	res.Game = &session
	return res, nil
}
