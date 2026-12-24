package guesttune

import (
	"context"
	"strings"
	"time"
)

const (
	getMatchContentRate     = "cmd display get-match-content-frame-rate-pref"
	disableMatchContentRate = "cmd display set-match-content-frame-rate-pref 0"
	matchContentRateNever   = "Match content frame rate type: 0"
)

// pinRenderMode uses Android's running DisplayModeDirector switching policy,
// not a game process modification. With min and peak already normalized to the
// virtual panel rate, SWITCHING_TYPE_NONE pins both primary and app-requested
// render ranges to the chosen physical mode instead of allowing divisors.
// It is intentionally a runtime-only binder call: AOSP's setModeSwitchingType
// does not persist MATCH_CONTENT_FRAME_RATE; a cold boot at <=60 Hz therefore
// uses the guest's original preference. Do not write that secure setting.
// This does not change game targets or explicitly modify battery/thermal settings.
func (m Service) pinRenderMode(ctx context.Context, i int) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	run := func(cmd string) (string, bool) {
		r := m.Shell(ctx, i, cmd, 5*time.Second)
		return strings.TrimSpace(r.Out), r.Code == 0
	}
	current, ok := run(getMatchContentRate)
	if !ok {
		return false
	}
	switch current {
	case matchContentRateNever:
		return true
	case "Match content frame rate type: 1", "Match content frame rate type: 2":
		// These are known values on the stock Android Next Play image.
	default:
		return false
	}
	if _, ok := run(disableMatchContentRate); !ok {
		return false
	}
	got, ok := run(getMatchContentRate)
	return ok && got == matchContentRateNever
}
