package guesttune

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
)

// Keep the original settings with the Android data they describe. A data reset
// also resets the backup. Never use a value read from the guest as shell code.
const refreshBackup = "secure modavd_refresh_rate_backup"
const readRefreshBackup = "settings --user 0 get " + refreshBackup
const readRefresh = "settings --user 0 get system peak_refresh_rate && settings --user 0 get system min_refresh_rate"

var refreshPair = regexp.MustCompile(`^(null|[0-9]{1,6}(\.[0-9]+)?):(null|[0-9]{1,6}(\.[0-9]+)?)$`)

// SyncRefresh runs after managed boot on stock/Next Play guests. hw.lcd.vsync
// controls the display mode, but Android can still render at a divisor of
// that rate unless its minimum render rate is raised too.
func (m Service) SyncRefresh(ctx context.Context, inst *avd.Instance, launched bool) bool {
	if inst == nil || inst.Config == nil {
		return false
	}
	track := inst.Engine.Runtime().Process == engine.LinuxNextProcess
	hz, invalid := inst.FPSSetting()
	if track && launched && invalid {
		return false
	}
	if !launched {
		// Resuming setup: config.ini may already describe the
		// next cold boot. Only use the running engine's hardware snapshot.
		var ok bool
		if hz, ok = runningHz(inst); !ok {
			return false
		}
	}
	if !m.syncRefresh(ctx, inst.Index, hz, track) {
		return false
	}
	// Next Play has a fixed virtual hardware mode. At high targets the
	// ordinary Android vote still permits app render-rate divisors.
	if inst.NextPlay() && hz > 60 {
		return m.pinRenderMode(ctx, inst.Index)
	}
	return true
}

// RestoreRenderMode reapplies the runtime-only policy after Android restarted
// under the same QEMU. The refresh settings persist, so they stay as they are.
func (m Service) RestoreRenderMode(ctx context.Context, inst *avd.Instance) bool {
	if inst == nil || inst.Config == nil {
		return false
	}
	if !inst.NextPlay() {
		return true
	}
	hz, ok := runningHz(inst)
	if !ok {
		return false
	}
	if hz <= 60 {
		return true
	}
	// Do not reassert a global policy after a guest-side change.
	if inst.Engine.Runtime().Process == engine.LinuxNextProcess && !m.ownsRefresh(ctx, inst.Index, hz) {
		return false
	}
	return m.pinRenderMode(ctx, inst.Index)
}

// runningHz reads the display mode of the running engine, not of the next boot.
func runningHz(inst *avd.Instance) (int, bool) {
	hw, err := avd.ReadIni(filepath.Join(inst.Dir, "hardware-qemu.ini"))
	if err != nil || hw.Value("hw.lcd.vsync") == "" {
		return 0, false
	}
	running := avd.Instance{Engine: inst.Engine, Config: hw}
	hz, invalid := running.FPSSetting()
	return hz, !invalid
}

// Keep the original one-pair protocol on platforms using the Windows
// or macOS setup. Linux also records which values we actually wrote.
func (m Service) syncRefresh(ctx context.Context, i, hz int, track bool) bool {
	budget := 5 * time.Second
	if track {
		// A cold Linux boot can take more than five seconds for all
		// readbacks. Keep the limit on each individual adb call.
		budget = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	run := func(cmd string) (string, bool) {
		r := m.Shell(ctx, i, cmd, 5*time.Second)
		return strings.TrimSpace(r.Out), r.Code == 0
	}
	saved, ok := run(readRefreshBackup)
	if !ok || len(saved) > 256 {
		return false
	}
	if hz <= 60 && saved == "null" {
		return true
	}
	if saved != "null" {
		first, _, extended := strings.Cut(saved, ",")
		if (extended && !track) || !refreshPair.MatchString(first) {
			return false
		}
	}
	read := func() (string, bool) {
		out, ok := run(readRefresh)
		if !track {
			pair := strings.Join(strings.Fields(out), ":")
			return pair, ok && refreshPair.MatchString(pair)
		}
		pair, valid := parseRefreshValues(out)
		return pair, ok && valid
	}
	current, ok := read()
	if !ok {
		return false
	}
	original := saved
	if track {
		original, ok = refreshOriginal(saved, current)
		if !ok {
			return false
		}
	} else if saved == "null" {
		original = current
	}
	target := original
	if hz > 60 {
		target = refreshTarget(hz)
	}
	backupCommand := func(value string) string {
		return "settings --user 0 put " + refreshBackup + " " + value + " && " + readRefreshBackup
	}
	store := func(value string) bool {
		if value == saved {
			return true
		}
		got, ok := run(backupCommand(value))
		if !ok || got != value {
			return false
		}
		saved = value
		return true
	}
	if !track && saved == "null" && !store(original) {
		return false
	}
	if current != target {
		if track {
			// Verify the recovery record and re-read both keys in the
			// same shell. Do not write if another app changed the pair.
			pending := original + "," + current + "," + target
			out, ok := run(backupCommand(pending) + " && " + readRefresh)
			record, values, sep := strings.Cut(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
			check, valid := parseRefreshValues(values)
			if !ok || !sep || record != pending || !valid || check != current {
				// No system setting has been written. A failure after
				// starting the write below must keep its recovery record.
				if record == pending {
					run(abortRefreshCommand(saved, current, pending))
				}
				return false
			}
		}
		write := func(key, value string) string {
			if value == "null" {
				return "settings --user 0 delete system " + key
			}
			return "settings --user 0 put system " + key + " " + value
		}
		peak, minRate, _ := strings.Cut(target, ":")
		cmd := write("peak_refresh_rate", peak) + " && " + write("min_refresh_rate", minRate)
		if track {
			// settings delete also prints a row count. Only parse the two reads.
			out, ok := run("{ " + cmd + "; } >/dev/null && " + readRefresh)
			if got, valid := parseRefreshValues(out); !ok || !valid || got != target {
				return false
			}
		} else {
			if _, ok := run(cmd); !ok {
				return false
			}
			if got, ok := read(); !ok || got != target {
				return false
			}
		}
	}
	if hz > 60 {
		return !track || store(original+","+target)
	}
	const clearBackup = "settings --user 0 delete " + refreshBackup
	if !track {
		_, ok := run(clearBackup)
		return ok
	}
	got, ok := run(clearBackup + " >/dev/null && " + readRefreshBackup)
	return ok && got == "null"
}
