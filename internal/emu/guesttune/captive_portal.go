package guesttune

import (
	"context"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/guest"
	"modavd/internal/guest/scripts"
	"modavd/internal/instsettings"
)

const (
	captivePortalHTTPSKey = "captive_portal_https_url"
	// NextPlayFallbackHTTPSURL is what a Windows new-engine Play guest switches to when the stock probe fails in it.
	NextPlayFallbackHTTPSURL = scripts.FallbackProbeURL
	ReadCaptivePortalHTTPS   = "settings get global " + captivePortalHTTPSKey
	writeCaptivePortalHTTPS  = "settings put global " + captivePortalHTTPSKey + " "
	captivePortalHTTPSBudget = 5 * time.Second
)

func CaptivePortalHTTPSCommand(url string) string {
	// adb shell runs this through the guest's shell, not an argv protocol.
	return writeCaptivePortalHTTPS + "'" + strings.ReplaceAll(url, "'", "'\"'\"'") + "'"
}

// SetupCaptivePortalHTTPSURL saves a URL pinned in modavd.toml. It does not change HTTPS
// certificate validation, the HTTP probe, or the active network. A NetworkMonitor
// that is already running keeps its old URL until the guest reconnects that network.
func (s *Service) SetupCaptivePortalHTTPSURL(ctx context.Context, i int, url string) {
	if url == "" || ctx.Err() != nil {
		return
	}
	op, cancel := context.WithTimeout(ctx, captivePortalHTTPSBudget)
	defer cancel()
	run := func(cmd string) adb.Result {
		// Ordinary shell access suffices on stock Android. Do not escalate
		// if the image's policy denies a read or write.
		return s.ADB.Run(op, adb.RunOptions{Serial: s.Root.Ports().Serial(i), Timeout: captivePortalHTTPSBudget,
			TotalTimeout: true, Raw: true}, "shell", cmd)
	}
	// adb errors can include the command line or the provider's output, so
	// never include them (or the URL) in the manager's diagnostics.
	outcome := syncCaptivePortalHTTPSURL(op, url, run)
	if ctx.Err() != nil {
		return
	}
	switch outcome {
	case probeInvalid:
		s.Log.Warnf("实例 %d 的 HTTPS 联网探测地址格式无效，本次不修改", i)
	case probeReadFailed:
		s.Log.Warnf("实例 %d 读不到现有 HTTPS 联网探测地址，本次不修改", i)
	case probeWriteFailed:
		s.Log.Warnf("实例 %d 未能保存 HTTPS 联网探测地址", i)
	case probeUnconfirmed:
		s.Log.Warnf("实例 %d 未能读回 HTTPS 联网探测地址，无法确认已保存", i)
	case probeSaved:
		s.Log.Infof("实例 %d 已保存 HTTPS 联网探测地址，请在安卓重连网络后验证", i)
	}
}

// CaptivePortalFallback reports whether the guest checks its stock probe itself: a Windows new-engine Play guest
// with no URL pinned in modavd.toml. Other guest images are left as they are.
func CaptivePortalFallback(windows, nextPlay bool, settings instsettings.Settings) bool {
	return windows && nextPlay && settings.CaptivePortalHTTPSURL == ""
}

// StartCaptivePortalFallback starts the guest's check in the background (modavd-netprobe.sh): with no probe URL
// set, it waits for Android's verdict on its network, and only when the stock probe failed saves
// NextPlayFallbackHTTPSURL and reconnects that network once, so this boot validates too. A boot does not wait
// for it: the network comes up and is judged a few seconds after Android reports the boot finished.
func (s *Service) StartCaptivePortalFallback(ctx context.Context, i int) {
	script, ok := s.PushGuestScript(ctx, i, guest.NetProbe)
	if !ok {
		return
	}
	result := s.Shell(ctx, i, "sh "+script+" daemon "+NextPlayFallbackHTTPSURL, 10*time.Second)
	if ctx.Err() == nil {
		s.ReportCaptivePortalFallback(i, result.Code)
	}
}

// ReportCaptivePortalFallback logs how the start of the check went, by whichever way.
func (s Service) ReportCaptivePortalFallback(i, code int) {
	if code != 0 {
		s.Log.Warnf("实例 %d 联网检测的兜底检查未启动（退出码 %d）", i, code)
	}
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
func syncCaptivePortalHTTPSURL(ctx context.Context, url string, run func(string) adb.Result) probeOutcome {
	if url == "" {
		return probeUnchanged
	}
	if !instsettings.ValidCaptivePortalHTTPSURL(url) {
		return probeInvalid
	}
	if ctx.Err() != nil {
		return probeReadFailed
	}
	before := run(ReadCaptivePortalHTTPS)
	if !before.OK() || before.Stderr != "" {
		return probeReadFailed
	}
	if strings.TrimSpace(string(before.Stdout)) == url {
		return probeUnchanged
	}
	if ctx.Err() != nil {
		return probeWriteFailed
	}
	if put := run(CaptivePortalHTTPSCommand(url)); !put.OK() || put.Stderr != "" {
		return probeWriteFailed
	}
	if ctx.Err() != nil {
		return probeUnconfirmed
	}
	after := run(ReadCaptivePortalHTTPS)
	if !after.OK() || after.Stderr != "" || strings.TrimSpace(string(after.Stdout)) != url {
		return probeUnconfirmed
	}
	return probeSaved
}
