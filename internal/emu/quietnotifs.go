package emu

// The system's own notifications that mean nothing on an emulator turned off (ModAVD/ModAVD#359): the mobile data
// warning and limit (eth0 counts as mobile data, so a game download soon passes the 2 GiB warning, and a limit would
// cut eth0) and the Safety Center's recommendations ("Set a screen lock"). Apps' notifications are not touched. What
// the guest does and why is in the script (modavd-quietnotifs.sh).
//
// Two parts, each once per instance and each with its own marker in mas-avd.json, like notificationSoundMuted
// (notifysound.go): an instance set up before this existed gets them at its next boot, and what the user changes
// afterwards (a data warning set in Settings is a policy of its own the system keeps anyway) is not undone at every
// boot.
//   - data (the warning and limit): from the first boot on, a new instance's first session may well download a game
//     past the warning, and nothing resets these settings later.
//   - safety (the Safety Center's notifications): not in the first boot of a new instance. Google Play services writes
//     the flag back to true some seconds after the script set it (measured 12-02), and this system has no
//     device_config override to pin it. A boot later it stays. Like the sound, it waits for "initialized".
//
// Not before the guest library fixes (afterBoot 0a): their framework restart would kill the phone process the carrier
// config is set through.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/guest"
	"modavd/internal/jsonord"
)

// The parts of the script and the instances.<i>.<key> in mas-avd.json that record each one as done.
const (
	quietPartData   = "data"
	quietPartSafety = "safety"

	dataAlertsQuietKey   = "dataAlertsQuiet"
	safetyCenterQuietKey = "safetyCenterQuiet"
)

// quietNotificationsTimeout bounds the whole step: the push, the script and the metadata write. The script waits for
// the carrier config to take the overrides (up to 12 s and the round that ends the wait) and for the policy to follow
// (up to 10 s more), and does the Safety Center part after that; each of its rounds is a handful of guest commands,
// which take a fraction of a second on a quiet host and several on a loaded one.
const quietNotificationsTimeout = 60 * time.Second

// systemNotificationsQuieted judges the script's output: its last line is "result: ok".
func systemNotificationsQuieted(out string) bool {
	return lastNonEmptyLine(out) == "result: ok"
}

// quietPartDone is whether the script says it did a part ("part data: ok").
func quietPartDone(out, part string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "part "+part+": ok" {
			return true
		}
	}
	return false
}

// quietWait is what the script says about the wait for the carrier config ("cc wait: rounds=2 seconds=3"): the round
// that read back right and the seconds it took; rounds 0 when the script says nothing. sim is set when the SIM never
// got LOADED and the read-back decided ("cc wait: rounds=13 seconds=12 sim=ABSENT").
type quietWait struct {
	rounds, seconds int
	sim             string
}

func parseQuietWait(out string) quietWait {
	for _, line := range strings.Split(out, "\n") {
		var w quietWait
		line = strings.TrimSpace(line)
		if n, _ := fmt.Sscanf(line, "cc wait: rounds=%d seconds=%d", &w.rounds, &w.seconds); n != 2 {
			continue
		}
		if _, sim, ok := strings.Cut(line, " sim="); ok {
			w.sim = strings.Fields(sim)[0]
		}
		return w
	}
	return quietWait{}
}

// quietOutcome is what one run did: which parts are done now, whether the Safety Center part was left for the next
// boot, what the script said about the wait, and the error (a part that was asked for and is not done, or the marker
// that could not be written).
type quietOutcome struct {
	data, safety bool
	safetyLater  bool
	wait         quietWait
	err          error
	metaErr      bool
}

// setupQuietNotifications pushes and runs the script for the parts the instance has not had. Only warnings: a failure
// leaves that part's marker unset and the next boot tries again (everything the script sets is idempotent).
func (m *Manager) setupQuietNotifications(ctx context.Context, i int) {
	m.quietSystemNotifications(ctx, i, func(ctx context.Context, parts []string) adb.Result {
		remote, ok := m.pushGuestScript(ctx, i, guest.QuietNotifs)
		if !ok {
			return adb.Result{Code: -1, Out: fmt.Sprintf("推送 %s 失败", guest.QuietNotifs)}
		}
		return m.shell(ctx, i, "su 0 sh "+remote+" "+strings.Join(parts, " "), quietNotificationsTimeout)
	})
}

// quietSystemNotifications bounds the whole step, including adb cleanup and metadata I/O.
func (m *Manager) quietSystemNotifications(ctx context.Context, i int, run func(context.Context, []string) adb.Result) {
	ctx, cancel := context.WithTimeout(ctx, quietNotificationsTimeout)
	defer cancel()
	ch := make(chan quietOutcome, 1)
	go func() { ch <- m.tryQuietSystemNotifications(ctx, i, run) }()
	select {
	case res := <-ch:
		if res.data {
			switch {
			case res.wait.sim != "":
				m.Log.Infof("实例 %d 已关掉系统流量提醒和流量上限（应用通知照常；SIM 状态一直是 %s，按运营商配置读回判的，等了 %d 秒）", i, res.wait.sim, res.wait.seconds)
			case res.wait.rounds > 0:
				m.Log.Infof("实例 %d 已关掉系统流量提醒和流量上限（应用通知照常；运营商配置第 %d 轮读回，等了 %d 秒）", i, res.wait.rounds, res.wait.seconds)
			default:
				m.Log.Infof("实例 %d 已关掉系统流量提醒和流量上限（应用通知照常）", i)
			}
		}
		if res.safety {
			m.Log.Infof("实例 %d 已关掉安全中心通知（应用通知照常）", i)
		}
		if res.safetyLater {
			m.Log.Infof("实例 %d 是新实例的第一次开机，安全中心通知留到下次开机再关（这时 Google 服务会把这一项改回去）", i)
		}
		switch {
		case res.err != nil && res.metaErr:
			m.Log.Warnf("实例 %d 系统流量提醒或安全中心通知已关，但结果没写进 mas-avd.json，下次开机再做一次: %v", i, res.err)
		case res.err != nil:
			m.Log.Warnf("实例 %d 没关掉系统流量提醒或安全中心通知（下次开机重试）: %s", i, res.err.Error())
		}
	case <-ctx.Done():
		m.Log.Warnf("实例 %d 没关掉系统流量提醒或安全中心通知（下次开机重试）: %s", i, ctx.Err().Error())
	}
}

func (m *Manager) tryQuietSystemNotifications(ctx context.Context, i int, run func(context.Context, []string) adb.Result) quietOutcome {
	meta, err := m.Root.ReadInstanceMeta(i)
	if err != nil {
		return quietOutcome{err: err}
	}
	var out quietOutcome
	var parts []string
	if !jsonTruthy(meta.Get(dataAlertsQuietKey)) {
		parts = append(parts, quietPartData)
	}
	if !jsonTruthy(meta.Get(safetyCenterQuietKey)) {
		if jsonTruthy(meta.Get("initialized")) {
			parts = append(parts, quietPartSafety)
		} else {
			out.safetyLater = true
		}
	}
	if len(parts) == 0 {
		return out
	}
	if err := ctx.Err(); err != nil {
		out.safetyLater = false
		out.err = err
		return out
	}
	res := run(ctx, parts)
	if err := ctx.Err(); err != nil {
		out.safetyLater = false
		out.err = err
		return out
	}
	out.data = slices.Contains(parts, quietPartData) && quietPartDone(res.Out, quietPartData)
	out.safety = slices.Contains(parts, quietPartSafety) && quietPartDone(res.Out, quietPartSafety)
	out.wait = parseQuietWait(res.Out)
	if res.Code != 0 || !systemNotificationsQuieted(res.Out) {
		out.err = errors.New(orText(tail(strings.Join(strings.Fields(res.Out), " "), 300), fmt.Sprintf("退出码 %d", res.Code)))
	}
	if !out.data && !out.safety {
		return out
	}
	if err := m.Root.EditInstanceMetaContext(ctx, i, func(meta *jsonord.Obj) error {
		if out.data {
			meta.Set(dataAlertsQuietKey, jsonord.NewBool(true))
		}
		if out.safety {
			meta.Set(safetyCenterQuietKey, jsonord.NewBool(true))
		}
		return nil
	}); err != nil {
		out.err, out.metaErr = err, true
	}
	return out
}
