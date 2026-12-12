package emu

// The system's own notifications that mean nothing on an emulator turned off (ModAVD/ModAVD#359): the mobile data
// warning and limit (eth0 counts as mobile data, so a game download soon passes the 2 GiB warning, and a limit would
// cut eth0) and the Safety Center's recommendations ("Set a screen lock"). Apps' notifications are not touched. What
// the guest does and why is in the script (modavd-quietnotifs.sh).
//
// Two parts, done differently:
//   - data (the warning and limit): once per instance, with its marker dataAlertsQuiet in mas-avd.json, like
//     notificationSoundMuted (notifysound.go). An instance set up before this existed gets it at its next boot, and
//     what the user changes afterwards (the user can set a data warning in Settings) is not undone at every boot. From
//     the first boot on: a new instance's first session may well download a game past the warning.
//   - safety (the Safety Center's notifications): at every boot, no marker. Google Play services (its configuration
//     sync) rewrites the privacy group of device_config from the server at times of its own, and this system has no
//     device_config override to pin the flag (measured 12-02; on a new instance's first boot it put the flag back to
//     true 17 s after it was set), so "done once" would turn into "not done" without anyone noticing. The flag has no
//     user interface (adb only), so there is no choice of the user's to overwrite; the script reads it first and
//     writes nothing when it is off already, so a boot that has nothing to do costs one get and logs nothing. A flag
//     that was put back during a boot is turned off again at the next one; until then a notification may show.
//
// Not before the guest library fixes (afterBoot 0a): their framework restart would kill the phone process the carrier
// config is set through.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/guest"
	"modavd/internal/jsonord"
)

// The parts of the script, and the instances.<i>.<key> in mas-avd.json that records the data part as done (the safety
// part has none: it runs at every boot).
const (
	quietPartData   = "data"
	quietPartSafety = "safety"

	dataAlertsQuietKey = "dataAlertsQuiet"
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

// quietSafetyWas is what the script says when it turned the Safety Center flag off ("safety_center: notifications off
// (was true)"): what the flag was at the boot ("true", "unset"). ok is false when it changed nothing ("already off"),
// or failed, or the line is not there.
func quietSafetyWas(out string) (was string, ok bool) {
	const prefix, suffix = "safety_center: notifications off (was ", ")"
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, prefix) || !strings.HasSuffix(line, suffix) {
			continue
		}
		was = strings.TrimSuffix(strings.TrimPrefix(line, prefix), suffix)
		if was != "" && !strings.ContainsAny(was, " \t") {
			return was, true
		}
	}
	return "", false
}

// quietOutcome is what one run did: which parts are done now, whether the Safety Center flag had to be turned off
// (and what it was), what the script said about the wait, and the error (a part that was asked for and is not done,
// or the marker that could not be written).
type quietOutcome struct {
	data, safety bool
	safetyWas    string // set when the script turned the flag off: its value at the boot
	wait         quietWait
	err          error
	metaErr      bool
}

// setupQuietNotifications pushes and runs the script: the data part when the instance has not had it, the Safety
// Center part at every boot. Only warnings: a failure leaves the data marker unset and the next boot tries again
// (everything the script sets is idempotent).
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
		if res.safetyWas != "" {
			m.Log.Infof("实例 %d 已关掉安全中心通知（应用通知照常；开机时这一项是 %s）", i, res.safetyWas)
		}
		switch {
		case res.err != nil && res.metaErr:
			m.Log.Warnf("实例 %d 系统流量提醒和流量上限已关，但结果没写进 mas-avd.json，下次开机再做一次: %v", i, res.err)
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
	// the Safety Center part at every boot, the first of a new instance included: where the flag is put back the
	// next boot turns it off again
	parts := []string{quietPartSafety}
	dataDone := jsonTruthy(meta.Get(dataAlertsQuietKey))
	if !dataDone {
		parts = []string{quietPartData, quietPartSafety}
	}
	if err := ctx.Err(); err != nil {
		out.err = err
		return out
	}
	res := run(ctx, parts)
	if err := ctx.Err(); err != nil {
		out.err = err
		return out
	}
	out.data = !dataDone && quietPartDone(res.Out, quietPartData)
	out.safety = quietPartDone(res.Out, quietPartSafety)
	if out.safety {
		if was, ok := quietSafetyWas(res.Out); ok {
			out.safetyWas = was
		}
	}
	out.wait = parseQuietWait(res.Out)
	if res.Code != 0 || !systemNotificationsQuieted(res.Out) {
		out.err = errors.New(orText(tail(strings.Join(strings.Fields(res.Out), " "), 300), fmt.Sprintf("退出码 %d", res.Code)))
	}
	if !out.data {
		// nothing to record: the safety part keeps no marker, and a data part done before has its own
		return out
	}
	if err := m.Root.EditInstanceMetaContext(ctx, i, func(meta *jsonord.Obj) error {
		meta.Set(dataAlertsQuietKey, jsonord.NewBool(true))
		return nil
	}); err != nil {
		out.err, out.metaErr = err, true
	}
	return out
}
