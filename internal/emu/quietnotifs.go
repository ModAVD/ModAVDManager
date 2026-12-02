package emu

// The system's own notifications that mean nothing on an emulator turned off (ModAVD/ModAVD#359): the mobile data
// warning and limit (eth0 counts as mobile data, so a game download soon passes the 2 GiB warning, and a limit would
// cut eth0) and the Safety Center's recommendations ("Set a screen lock"). Apps' notifications are not touched. What
// the guest does and why is in the script (modavd-quietnotifs.sh).
//
// Once per instance, recorded in mas-avd.json like notificationSoundMuted (notifysound.go): an instance set up before
// this existed gets it at its next boot, and what the user changes afterwards (a data warning set in Settings is a
// policy of its own the system keeps anyway) is not undone at every boot. Unlike the sound, from the first boot on: a
// new instance's first session may well download a game past the warning, and nothing resets these settings later.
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

// systemNotificationsQuietKey is instances.<i>.systemNotificationsQuiet in mas-avd.json: true once the data warning
// and limit and the Safety Center's notifications were turned off.
const systemNotificationsQuietKey = "systemNotificationsQuiet"

// quietNotificationsTimeout bounds the whole step: the push, the script (it waits up to 12 s for the carrier config
// to take the overrides and then up to 10 s for the policy to follow it, each with the round that ends the wait: about
// 30 s at most) and the metadata write.
const quietNotificationsTimeout = 45 * time.Second

// systemNotificationsQuieted judges the script's output: its last line is "result: ok".
func systemNotificationsQuieted(out string) bool {
	return lastNonEmptyLine(out) == "result: ok"
}

// quietWait is what the script says about the wait for the carrier config ("cc wait: rounds=2 seconds=3"): the round
// that read back right and the seconds it took; rounds 0 when the script says nothing.
type quietWait struct{ rounds, seconds int }

func parseQuietWait(out string) quietWait {
	for _, line := range strings.Split(out, "\n") {
		var w quietWait
		if n, _ := fmt.Sscanf(strings.TrimSpace(line), "cc wait: rounds=%d seconds=%d", &w.rounds, &w.seconds); n == 2 {
			return w
		}
	}
	return quietWait{}
}

// setupQuietNotifications pushes and runs the script unless the instance has had it. Only warnings: a failure leaves
// the marker unset and the next boot tries again (everything the script sets is idempotent).
func (m *Manager) setupQuietNotifications(ctx context.Context, i int) {
	m.quietSystemNotifications(ctx, i, func(ctx context.Context) adb.Result {
		remote, ok := m.pushGuestScript(ctx, i, guest.QuietNotifs)
		if !ok {
			return adb.Result{Code: -1, Out: fmt.Sprintf("推送 %s 失败", guest.QuietNotifs)}
		}
		return m.shell(ctx, i, "su 0 sh "+remote, quietNotificationsTimeout)
	})
}

// quietSystemNotifications bounds the whole step, including adb cleanup and metadata I/O.
func (m *Manager) quietSystemNotifications(ctx context.Context, i int, run func(context.Context) adb.Result) {
	ctx, cancel := context.WithTimeout(ctx, quietNotificationsTimeout)
	defer cancel()
	type result struct {
		done bool
		wait quietWait
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		done, wait, err := m.tryQuietSystemNotifications(ctx, i, run)
		ch <- result{done, wait, err}
	}()
	select {
	case res := <-ch:
		switch {
		case res.err != nil && res.done:
			m.Log.Warnf("实例 %d 系统流量提醒和安全中心通知已关，但结果没写进 mas-avd.json，下次开机再做一次: %v", i, res.err)
		case res.err != nil:
			m.Log.Warnf("实例 %d 没关掉系统流量提醒和安全中心通知（下次开机重试）: %s", i, res.err.Error())
		case res.done && res.wait.rounds > 0:
			m.Log.Infof("实例 %d 已关掉系统流量提醒、流量上限和安全中心通知（应用通知照常；运营商配置第 %d 轮读回，等了 %d 秒）", i, res.wait.rounds, res.wait.seconds)
		case res.done:
			m.Log.Infof("实例 %d 已关掉系统流量提醒、流量上限和安全中心通知（应用通知照常）", i)
		}
	case <-ctx.Done():
		m.Log.Warnf("实例 %d 没关掉系统流量提醒和安全中心通知（下次开机重试）: %s", i, ctx.Err().Error())
	}
}

func (m *Manager) tryQuietSystemNotifications(ctx context.Context, i int, run func(context.Context) adb.Result) (bool, quietWait, error) {
	meta, err := m.Root.ReadInstanceMeta(i)
	if err != nil {
		return false, quietWait{}, err
	}
	if jsonTruthy(meta.Get(systemNotificationsQuietKey)) {
		return false, quietWait{}, nil
	}
	if err := ctx.Err(); err != nil {
		return false, quietWait{}, err
	}
	res := run(ctx)
	if res.Code != 0 || !systemNotificationsQuieted(res.Out) {
		if err := ctx.Err(); err != nil {
			return false, quietWait{}, err
		}
		return false, quietWait{}, errors.New(orText(tail(strings.Join(strings.Fields(res.Out), " "), 300), fmt.Sprintf("退出码 %d", res.Code)))
	}
	err = m.Root.EditInstanceMetaContext(ctx, i, func(meta *jsonord.Obj) error {
		meta.Set(systemNotificationsQuietKey, jsonord.NewBool(true))
		return nil
	})
	return true, parseQuietWait(res.Out), err
}
