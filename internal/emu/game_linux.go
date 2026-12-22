//go:build linux && amd64

package emu

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/game"
	"modavd/internal/engine"
	"modavd/internal/errs"
)

func GameSessionsSupported() bool {
	return engine.Next.Runtime().Window == engine.WindowManager && strings.TrimSpace(os.Getenv("DISPLAY")) != ""
}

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
	release := sync.OnceFunc(lock.Unlock)
	defer release()

	res, err := m.bootAndCount(ctx, i, opt)
	if err != nil || res == nil {
		return res, err
	}
	if !res.gameWindowReady {
		return res, gameWindowError()
	}
	q := res.qemu
	if q.PID == 0 || q.Created == 0 || !q.Alive() || !isUUID(res.gameBootID) {
		return nil, errs.Newf(errs.LaunchFailed, "无法确认实例 %d 仍是这次启动的模拟器", i)
	}
	guest := appGuestOf(m, i)
	g := game.Session{BootID: res.gameBootID, Alive: q.Alive, Shell: guest.Shell}
	// OpenApp polls the foreground under a child context. Stop that poll
	// immediately on a lost boot, preserving the reason across cancellation.
	launchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	end := ""
	guest.Shell = func(c context.Context, cmd string, timeout time.Duration) adb.Result {
		r := g.LaunchShell(c, cmd, timeout)
		if end == "" {
			end = g.LaunchEnd(r)
			if end != "" {
				cancel()
			}
		}
		return r
	}
	launcher := m.appLauncher()
	launcher.GuestOf = func(int) appGuest { return guest }
	res.App = launcher.OpenApp(launchCtx, i, *opt.Launch)
	cancel()
	if end == "" && ctx.Err() != nil {
		end = "canceled"
	}
	if end != "" {
		res.Game = &game.Result{Window: "unavailable", End: end, Interrupted: true}
		res.App.OK, res.App.Advice, res.App.State = false, "", ""
		switch end {
		case "rebooted":
			res.App.Code, res.App.Message = errs.LaunchFailed, "Android 已重启，游戏启动已中断"
		case "stopped":
			res.App.Code, res.App.Message = errs.LaunchFailed, "模拟器已退出，游戏启动已中断"
		case "canceled":
			res.App.Code, res.App.Message = errs.Canceled, "已取消"
		}
		return res, nil
	}
	if !res.App.OK {
		return res, nil
	}

	session := g.AwaitWindow(ctx, *opt.Launch)
	release()
	if opt.WaitGame && session.End == "" {
		session.End = g.WaitExit(ctx, *opt.Launch)
	}
	res.Game = &session
	return res, nil
}
