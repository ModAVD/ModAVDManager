// Package game observes window readiness and the lifetime of one game.
package game

import (
	"context"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/appctl"
	"modavd/internal/emu/contract"
)

// Result reports Android-side evidence only. A drawn application
// window does not mean that the game has finished loading.
type Result struct {
	Window string `json:"window"`
	End    string `json:"end,omitempty"`
}

// Session binds one app launch and its observations to one guest boot. It has no way to stop a
// process or an instance, including one borrowed from another client.
type Session struct {
	BootID string
	Alive  func() bool
	Shell  func(context.Context, string, time.Duration) adb.Result
}

type gameTracker struct {
	state       presence
	since, last time.Time
}

func (t *gameTracker) observe(now time.Time, state presence) string {
	// A long gap (for example, host sleep) is not evidence of absence.
	// A normal sample can take three seconds plus a two-second pause.
	if state != t.state || t.since.IsZero() || (state == absent && now.Sub(t.last) > 6*time.Second) {
		t.state, t.since = state, now
	}
	t.last = now
	switch {
	case state == absent && now.Sub(t.since) >= 12*time.Second:
		return "exited"
	case state == unknown && now.Sub(t.since) >= 30*time.Second:
		return "disconnected"
	}
	return ""
}

// LaunchShell is used for appctl's preflight, am start and foreground check.
// The guard and the command must run in the same guest shell. A separate
// boot check could complete just before a reboot or ADB reconnect.
func (g Session) LaunchShell(ctx context.Context, cmd string, timeout time.Duration) adb.Result {
	if ctx.Err() != nil || !contract.IsBootID(g.BootID) || !g.Alive() {
		return adb.Result{Code: 75, Out: "Error: game session ended"}
	}
	check := `[ "$(cat /proc/sys/kernel/random/boot_id)" = ` + g.BootID + ` ] || { echo 'Error: guest boot changed'; exit 75; }
`
	return g.Shell(ctx, check+cmd, timeout)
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
	if ctx.Err() != nil {
		r.End = "canceled"
	}
	return r
}

// WaitExit only observes the guest. It holds no locks or window resources.
func (g Session) WaitExit(ctx context.Context, target appctl.AppTarget) string {
	if target.Validate() != nil || !contract.IsBootID(g.BootID) {
		return "disconnected"
	}
	var tracker gameTracker
	for ctx.Err() == nil {
		s := g.probe(ctx, target.Package, false)
		if s.end != "" {
			return s.end
		}
		if end := tracker.observe(time.Now(), s.presence); end != "" {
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
