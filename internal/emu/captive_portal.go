package emu

import (
	"context"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/instsettings"
)

const (
	captivePortalHTTPSKey    = "captive_portal_https_url"
	nextPlayDefaultHTTPSURL  = "https://connect.rom.miui.com/generate_204"
	readCaptivePortalHTTPS   = "settings get global " + captivePortalHTTPSKey
	writeCaptivePortalHTTPS  = "settings put global " + captivePortalHTTPSKey + " "
	captivePortalHTTPSBudget = 5 * time.Second
)

func captivePortalHTTPSCommand(url string) string {
	// adb shell runs this through the guest's shell, not an argv protocol.
	return writeCaptivePortalHTTPS + "'" + strings.ReplaceAll(url, "'", "'\"'\"'") + "'"
}

// setupCaptivePortalHTTPSURL does not change HTTPS
// certificate validation, the HTTP probe, or the active network. A NetworkMonitor
// that is already running keeps its old URL until the guest reconnects that network.
func (m *Manager) setupCaptivePortalHTTPSURL(ctx context.Context, i int, url string, onlyIfUnset bool) {
	if url == "" || ctx.Err() != nil {
		return
	}
	op, cancel := context.WithTimeout(ctx, captivePortalHTTPSBudget)
	defer cancel()
	run := func(cmd string) adb.Result {
		// Ordinary shell access suffices on stock Android. Do not escalate
		// if the image's policy denies a read or write.
		return m.ADB.Run(op, adb.RunOptions{Serial: m.Root.Ports().Serial(i), Timeout: captivePortalHTTPSBudget,
			TotalTimeout: true, Raw: true}, "shell", cmd)
	}
	// adb errors can include the command line or the provider's output, so
	// never include them (or the URL) in the manager's diagnostics.
	outcome := syncCaptivePortalHTTPSURL(op, url, onlyIfUnset, run)
	if ctx.Err() != nil {
		return
	}
	switch outcome {
	case probeInvalid:
		m.Log.Warnf("实例 %d 的 HTTPS 联网探测地址格式无效，本次不修改", i)
	case probeReadFailed:
		m.Log.Warnf("实例 %d 读不到现有 HTTPS 联网探测地址，本次不修改", i)
	case probeWriteFailed:
		m.Log.Warnf("实例 %d 未能保存 HTTPS 联网探测地址", i)
	case probeUnconfirmed:
		m.Log.Warnf("实例 %d 未能读回 HTTPS 联网探测地址，无法确认已保存", i)
	case probeSaved:
		m.Log.Infof("实例 %d 已保存 HTTPS 联网探测地址，请在安卓重连网络后验证", i)
	}
}

// nextCaptivePortalHTTPSURL returns a fixed override, or a seed-only default
// for the Windows Android 37 Play Store image. Keep other guest images unchanged.
func nextCaptivePortalHTTPSURL(windows, nextPlay bool, settings instsettings.Settings) (url string, onlyIfUnset bool) {
	if windows && nextPlay && settings.CanSeedCaptivePortalHTTPSURL() {
		return nextPlayDefaultHTTPSURL, true
	}
	return settings.CaptivePortalHTTPSURL, false
}

type probeOutcome uint8

const (
	probeUnchanged probeOutcome = iota
	probeInvalid
	probeReadFailed
	probeWriteFailed
	probeUnconfirmed
	probeSaved
)

// syncCaptivePortalHTTPSURL deliberately does not replace an unreadable value,
// and accepts a successful settings put only after verifying its readback.
func syncCaptivePortalHTTPSURL(ctx context.Context, url string, onlyIfUnset bool, run func(string) adb.Result) probeOutcome {
	if url == "" {
		return probeUnchanged
	}
	if !instsettings.ValidCaptivePortalHTTPSURL(url) {
		return probeInvalid
	}
	if ctx.Err() != nil {
		return probeReadFailed
	}
	before := run(readCaptivePortalHTTPS)
	if !before.OK() || before.Stderr != "" {
		return probeReadFailed
	}
	current := strings.TrimSpace(string(before.Stdout))
	if current == url || (onlyIfUnset && current != "null") {
		return probeUnchanged
	}
	if ctx.Err() != nil {
		return probeWriteFailed
	}
	if put := run(captivePortalHTTPSCommand(url)); !put.OK() || put.Stderr != "" {
		return probeWriteFailed
	}
	if ctx.Err() != nil {
		return probeUnconfirmed
	}
	after := run(readCaptivePortalHTTPS)
	if !after.OK() || after.Stderr != "" || strings.TrimSpace(string(after.Stdout)) != url {
		return probeUnconfirmed
	}
	return probeSaved
}
