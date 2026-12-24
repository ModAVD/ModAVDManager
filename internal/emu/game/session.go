// Package game observes window readiness and the lifetime of one game.
package game

import (
	"context"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/appctl"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
)

// Result separates presentation interruptions from later watch events. A drawn
// window does not mean that the game has finished loading.
type Result struct {
	Window      string `json:"window"`
	End         string `json:"end,omitempty"`
	Interrupted bool   `json:"interrupted,omitempty"`
}

type Shell = func(context.Context, string, time.Duration) adb.Result

// Session binds one app launch and its observations to one guest boot. It has no way to stop a
// process or an instance, including one borrowed from another client.
type Session struct {
	BootID string
	Alive  func() bool
	Shell  Shell
}

type gameTracker struct {
	state   presence
	last    time.Time
	elapsed time.Duration
}

func (t *gameTracker) observe(start, now time.Time, state presence) string {
	// Measure the unsampled gap separately from the probe itself. A slow
	// shell may outlive its deadline. Credit at most one normal polling
	// cycle for it, and use wall time to notice suspend on a stopped clock.
	gap := start.Round(0).Sub(t.last.Round(0))
	slept := now.Round(0).Sub(start.Round(0)) - now.Sub(start)
	if state != t.state || t.last.IsZero() || gap < 0 || gap > 6*time.Second || slept > 6*time.Second {
		t.elapsed = 0
	} else {
		t.elapsed += min(now.Sub(t.last), 5*time.Second)
	}
	t.state, t.last = state, now
	switch {
	case state == absent && t.elapsed >= 12*time.Second:
		return "exited"
	case state == unknown && t.elapsed >= 30*time.Second:
		return "disconnected"
	}
	return ""
}

const bootChanged = "modavd-game-boot-changed"

// LaunchShell guards appctl's preflight, am start and foreground check.
// A separate boot check could complete just before a reboot or reconnect.
// Only a valid, different boot ID is evidence of a reboot.
func (g Session) LaunchShell(ctx context.Context, cmd string, timeout time.Duration) adb.Result {
	if ctx.Err() != nil || !contract.IsBootID(g.BootID) || !g.Alive() {
		return adb.Result{Code: 75, Out: "Error: game session ended"}
	}
	check := `boot=$(cat /proc/sys/kernel/random/boot_id) || exit 1
[ "$boot" = ` + g.BootID + ` ] || { echo "` + bootChanged + ` $boot"; exit 75; }
`
	return g.Shell(ctx, check+cmd, timeout)
}

// ADB combines stderr and stdout. Ignore only complete diagnostic lines
// before the reply. Never search arbitrary text for a boot marker.
func guestReply(out string) string {
	out = strings.TrimSpace(strings.ReplaceAll(out, "\r\n", "\n"))
	for {
		line, rest, more := strings.Cut(out, "\n")
		lower := strings.ToLower(line)
		if !more || (!strings.HasPrefix(lower, "warning:") && !strings.HasPrefix(lower, "adb: warning:")) {
			return out
		}
		out = strings.TrimSpace(rest)
	}
}

// LaunchEnd distinguishes an interrupted boot from an unrelated app exit code.
func (g Session) LaunchEnd(r adb.Result) string {
	if !g.Alive() {
		return "stopped"
	}
	id, ok := strings.CutPrefix(guestReply(r.Out), bootChanged+" ")
	if r.Code == 75 && ok && contract.IsBootID(id) && id != g.BootID {
		return "rebooted"
	}
	return ""
}

// Present launches the app on this boot and waits for its first visible window.
// A failed app launch has no window result unless the session was interrupted.
func (g Session) Present(ctx context.Context, target appctl.AppTarget, open func(context.Context, Shell) *appctl.AppLaunch) (*appctl.AppLaunch, *Result) {
	// OpenApp polls the foreground under a child context. Stop that poll
	// immediately on a lost boot, preserving the reason across cancellation.
	launchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	end := ""
	shell := func(c context.Context, cmd string, timeout time.Duration) adb.Result {
		r := g.LaunchShell(c, cmd, timeout)
		if end == "" {
			end = g.LaunchEnd(r)
			if end != "" {
				cancel()
			}
		}
		return r
	}
	app := open(launchCtx, shell)
	cancel()
	if end == "" && ctx.Err() != nil {
		end = "canceled"
	}
	if end != "" {
		result := &Result{Window: "unavailable", End: end, Interrupted: true}
		app.OK, app.Advice, app.State = false, "", ""
		switch end {
		case "rebooted":
			app.Code, app.Message = errs.LaunchFailed, "Android 已重启，游戏启动已中断"
		case "stopped":
			app.Code, app.Message = errs.LaunchFailed, "模拟器已退出，游戏启动已中断"
		case "canceled":
			app.Code, app.Message = errs.Canceled, "已取消"
		}
		return app, result
	}
	if !app.OK {
		return app, nil
	}
	result := g.AwaitWindow(ctx, target)
	return app, &result
}

// AwaitWindow waits briefly for a drawn window after appctl confirms the
// foreground activity. The caller can now release its launch lock and window.
func (g Session) AwaitWindow(ctx context.Context, target appctl.AppTarget) Result {
	r := Result{Window: "unavailable"}
	if target.Validate() != nil || !contract.IsBootID(g.BootID) {
		return r
	}

	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	for deadline.Err() == nil {
		s := g.probe(deadline, target.Package, true)
		if s.end != "" {
			r.End = s.end
			break
		}
		if s.drawn {
			r.Window = "drawn"
			break
		}
		if s.presence != unknown {
			r.Window = "timeout"
		}
		gamePause(deadline, 350*time.Millisecond)
	}
	cancel()
	if r.End == "" && ctx.Err() != nil {
		r.End = "canceled"
	}
	r.Interrupted = r.End != ""
	return r
}

// WaitExit only observes the guest. It holds no locks or window resources.
func (g Session) WaitExit(ctx context.Context, target appctl.AppTarget) string {
	if target.Validate() != nil || !contract.IsBootID(g.BootID) {
		return "disconnected"
	}
	var tracker gameTracker
	for ctx.Err() == nil {
		start := time.Now()
		s := g.probe(ctx, target.Package, false)
		if s.end != "" {
			return s.end
		}
		if ctx.Err() != nil {
			return "canceled"
		}
		if end := tracker.observe(start, time.Now(), s.presence); end != "" {
			return end
		}
		gamePause(ctx, 2*time.Second)
	}
	return "canceled"
}

func gamePause(ctx context.Context, interval time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(interval):
	}
}
