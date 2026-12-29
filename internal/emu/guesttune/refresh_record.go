package guesttune

import (
	"context"
	"strconv"
	"strings"
	"time"

	"modavd/internal/engine"
)

func parseRefreshValues(out string) (string, bool) {
	peak, minRate, sep := strings.Cut(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	pair := peak + ":" + minRate
	return pair, sep && len(pair) <= 80 && refreshPair.MatchString(pair)
}

func refreshTarget(hz int) string {
	rate := strconv.Itoa(hz) + ".0"
	return rate + ":" + rate
}

func managedValue(value string) bool {
	digits, _, _ := strings.Cut(value, ".")
	n, err := strconv.Atoi(digits)
	return err == nil && n > 60 && n <= engine.NextLegacyMaxFPS && value == strconv.Itoa(n)+".0"
}

func managedRate(pair string) bool {
	peak, minRate, _ := strings.Cut(pair, ":")
	return peak == minRate && managedValue(peak)
}

// New records store original,owned. During a two-key write, also persist
// the intended pair. Recover only the previous, partial or complete write.
// A legacy Linux backup has only the original pair. On the first upgrade,
// accept the exact high-rate format the previous manager used as well.
func refreshOriginal(saved, current string) (string, bool) {
	if saved == "null" {
		return current, true
	}
	parts := strings.Split(saved, ",")
	if len(parts) > 3 {
		return "", false
	}
	for _, p := range parts {
		if len(p) > 80 || !refreshPair.MatchString(p) {
			return "", false
		}
	}
	switch len(parts) {
	case 1:
		return parts[0], current == parts[0] || managedRate(current)
	case 2:
		return parts[0], managedRate(parts[1]) && current == parts[1]
	default:
		if parts[2] != parts[0] && !managedRate(parts[2]) {
			return "", false
		}
		nextPeak, _, _ := strings.Cut(parts[2], ":")
		// A retried write may itself start on a partial pair. Neither
		// field may have come from outside the original or managed values.
		originalPeak, originalMin, _ := strings.Cut(parts[0], ":")
		oldPeak, oldMin, _ := strings.Cut(parts[1], ":")
		if (oldPeak != originalPeak && !managedValue(oldPeak)) || (oldMin != originalMin && !managedValue(oldMin)) {
			return "", false
		}
		return parts[0], current == parts[1] || current == parts[2] || current == nextPeak+":"+oldMin
	}
}

func (m Service) ownsRefresh(ctx context.Context, i, hz int) bool {
	backup := m.Shell(ctx, i, readRefreshBackup, 5*time.Second)
	saved := strings.TrimSpace(backup.Out)
	if backup.Code != 0 || len(saved) > 256 || !strings.Contains(saved, ",") {
		return false
	}
	values := m.Shell(ctx, i, readRefresh, 5*time.Second)
	current, ok := parseRefreshValues(strings.TrimSpace(values.Out))
	if !ok || values.Code != 0 || current != refreshTarget(hz) {
		return false
	}
	_, owned := refreshOriginal(saved, current)
	return owned
}

// An aborted preflight must not claim the other writer's values on the next
// boot. Only undo our own pending record. All pairs have been validated.
// For a legacy backup, retain the known preflight pair, not a fresh guess
// about who wrote the values after it changed.
func abortRefreshCommand(saved, current, pending string) string {
	if saved != "null" && !strings.Contains(saved, ",") {
		if saved == current {
			saved = "null"
		} else {
			saved += "," + current
		}
	}
	undo := "settings --user 0 delete " + refreshBackup
	if saved != "null" {
		undo = "settings --user 0 put " + refreshBackup + " " + saved
	}
	return `if [ "$(` + readRefreshBackup + `)" = "` + pending + `" ]; then ` + undo + "; fi"
}
