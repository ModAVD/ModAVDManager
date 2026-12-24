package guesttune

// The system's own mobile data warning and data limit turned off (ModAVD/ModAVD#359): eth0 counts as mobile data, so
// a game download soon passes the 2 GiB warning, and a limit would cut eth0. Apps' notifications are not touched. What
// the guest does and why is in modavd-quietnotifs.sh (Classic) and dataalerts/DataAlerts.java (Next Play).
//
// Once per instance, with its marker dataAlertsQuiet in mas-avd.json, like notificationSoundMuted (notifysound.go).
// An instance set up before this existed gets it at its next boot, and what the user changes afterwards (the user can
// set a data warning in Settings) is not undone at every boot. From the first boot on: a new instance's first session
// may well download a game past the warning. An instance that has the marker is not touched at all: nothing is pushed
// or run.
//
// Not before the guest library fixes (afterBoot 0a): their framework restart would kill the phone process the carrier
// config is set through.

import (
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/guest"
	"modavd/internal/jsonord"
)

// The part of the script that is run, and the instances.<i>.<key> in mas-avd.json that records it as done.
const (
	quietPartData = "data"

	dataAlertsQuietKey = "dataAlertsQuiet"
)

// quietNotificationsTimeout bounds the whole step: the push, the script and the metadata write. The script waits for
// the carrier config to take the overrides (up to 12 s and the round that ends the wait) and for the policy to follow
// (up to 10 s more); each of its rounds is a handful of guest commands, which take a fraction of a second on a quiet
// host and several on a loaded one.
const quietNotificationsTimeout = 60 * time.Second

// systemNotificationsQuieted judges the script's output: its last line is "result: ok".
func systemNotificationsQuieted(out string) bool {
	return contract.LastNonEmptyLine(out) == "result: ok"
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

// quietOutcome is what one run did: whether the data part is done now, what the script said about the wait, and the
// error (the part is not done, or the marker could not be written).
type quietOutcome struct {
	data    bool
	wait    quietWait
	err     error
	metaErr bool
}

// setupQuietNotifications pushes and runs the script when the instance has not had it. Only warnings: a failure leaves
// the data marker unset and the next boot tries again (everything the script sets is idempotent).
func (m *Service) SetupQuietNotifications(ctx context.Context, i int) {
	m.quietSystemNotifications(ctx, i, func(ctx context.Context, parts []string) adb.Result {
		remote, ok := m.PushGuestScript(ctx, i, guest.QuietNotifs)
		if !ok {
			return adb.Result{Code: -1, Out: fmt.Sprintf("推送 %s 失败", guest.QuietNotifs)}
		}
		return m.Shell(ctx, i, "su 0 sh "+remote+" "+strings.Join(parts, " "), quietNotificationsTimeout)
	})
}

//go:embed dataalerts/classes.dex
var dataAlertsDex []byte

// SetupNextDataAlerts uses Android's policy service. The Play user build rejects
// cmd phone cc even as root. Keep the helper in a private, root-owned directory.
func (m Service) SetupNextDataAlerts(ctx context.Context, i int) {
	m.quietSystemNotifications(ctx, i, func(ctx context.Context, _ []string) adb.Result {
		script := `umask 077; d=$(mktemp -d /data/local/modavd-net.XXXXXXXX) || exit 1; ` +
			`trap "rm -f $d/policy.dex; rmdir $d" 0; ` +
			`printf %s ` + base64.StdEncoding.EncodeToString(dataAlertsDex) + ` | base64 -d > "$d/policy.dex" && ` +
			`chmod 400 "$d/policy.dex" && CLASSPATH="$d/policy.dex" timeout -k 1 5 app_process / org.modavd.net.DataAlerts`
		return m.Su(ctx, i, script, 10*time.Second)
	})
}

// quietSystemNotifications bounds the whole step, including adb cleanup and metadata I/O.
func (m *Service) quietSystemNotifications(ctx context.Context, i int, run func(context.Context, []string) adb.Result) {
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
				m.Log.Infof("实例 %d 已处理系统默认流量提醒和上限（保留手动设置和应用通知）", i)
			}
		}
		switch {
		case res.err != nil && res.metaErr:
			m.Log.Warnf("实例 %d 系统流量提醒和流量上限已关，但结果没写进 mas-avd.json，下次开机再做一次: %v", i, res.err)
		case res.err != nil:
			m.Log.Warnf("实例 %d 没关掉系统流量提醒和流量上限（下次开机重试）: %s", i, res.err.Error())
		}
	case <-ctx.Done():
		m.Log.Warnf("实例 %d 没关掉系统流量提醒和流量上限（下次开机重试）: %s", i, ctx.Err().Error())
	}
}

func (m *Service) tryQuietSystemNotifications(ctx context.Context, i int, run func(context.Context, []string) adb.Result) quietOutcome {
	meta, err := m.Root.ReadInstanceMeta(i)
	if err != nil {
		return quietOutcome{err: err}
	}
	var out quietOutcome
	if contract.JSONTruthy(meta.Get(dataAlertsQuietKey)) {
		// done at an earlier boot: nothing is pushed, run or written
		return out
	}
	if err := ctx.Err(); err != nil {
		out.err = err
		return out
	}
	res := run(ctx, []string{quietPartData})
	if err := ctx.Err(); err != nil {
		out.err = err
		return out
	}
	if res.Code != 0 || !systemNotificationsQuieted(res.Out) || !quietPartDone(res.Out, quietPartData) {
		out.err = errors.New(contract.OrText(contract.Tail(strings.Join(strings.Fields(res.Out), " "), 300), fmt.Sprintf("退出码 %d", res.Code)))
		return out
	}
	out.data = true
	out.wait = parseQuietWait(res.Out)
	if err := m.Root.EditInstanceMetaContext(ctx, i, func(meta *jsonord.Obj) error {
		meta.Set(dataAlertsQuietKey, jsonord.NewBool(true))
		return nil
	}); err != nil {
		out.err, out.metaErr = err, true
	}
	return out
}
