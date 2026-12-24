package guesttune

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modavd/internal/avd"
)

// Keep the original settings with the Android data they describe. A data reset
// also resets the backup. Never use a value read from the guest as shell code.
const refreshBackup = "secure modavd_refresh_rate_backup"
const readRefresh = "settings --user 0 get system peak_refresh_rate && settings --user 0 get system min_refresh_rate"

var refreshPair = regexp.MustCompile(`^(null|[0-9]{1,6}(\.[0-9]+)?):(null|[0-9]{1,6}(\.[0-9]+)?)$`)

// SyncRefresh runs after managed boot on stock/Next Play guests. hw.lcd.vsync
// controls the display mode, but Android can still render at a divisor of
// that rate unless its minimum render rate is raised too.
func (m Service) SyncRefresh(ctx context.Context, inst *avd.Instance, launched bool) bool {
	hz := inst.FPS()
	if !launched {
		// Resuming setup: config.ini may already describe the
		// next cold boot. Only use the running engine's hardware snapshot.
		var ok bool
		if hz, ok = runningHz(inst); !ok {
			return false
		}
	}
	if !m.syncRefresh(ctx, inst.Index, hz) {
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
	if !inst.NextPlay() {
		return true
	}
	hz, ok := runningHz(inst)
	if !ok {
		return false
	}
	return hz <= 60 || m.pinRenderMode(ctx, inst.Index)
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

func (m Service) syncRefresh(ctx context.Context, i, hz int) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	run := func(cmd string) (string, bool) {
		r := m.Shell(ctx, i, cmd, 5*time.Second)
		return strings.TrimSpace(r.Out), r.Code == 0
	}
	backup, ok := run("settings --user 0 get " + refreshBackup)
	if !ok || (backup != "null" && !refreshPair.MatchString(backup)) {
		return false
	}
	if hz <= 60 && backup == "null" {
		return true
	}
	read := func() (string, bool) {
		out, ok := run(readRefresh)
		pair := strings.Join(strings.Fields(out), ":")
		return pair, ok && refreshPair.MatchString(pair)
	}
	current, ok := read()
	if !ok {
		return false
	}
	target := backup
	if hz > 60 {
		if backup == "null" {
			got, ok := run("settings --user 0 put " + refreshBackup + " " + current +
				" && settings --user 0 get " + refreshBackup)
			if !ok || got != current {
				return false
			}
		}
		rate := strconv.Itoa(hz) + ".0"
		target = rate + ":" + rate
	}
	if current != target {
		write := func(key, value string) string {
			if value == "null" {
				return "settings --user 0 delete system " + key
			}
			return "settings --user 0 put system " + key + " " + value
		}
		peak, minRate, _ := strings.Cut(target, ":")
		if _, ok := run(write("peak_refresh_rate", peak) + " && " + write("min_refresh_rate", minRate)); !ok {
			return false
		}
		if got, ok := read(); !ok || got != target {
			return false
		}
	}
	if hz <= 60 {
		_, ok = run("settings --user 0 delete " + refreshBackup)
	}
	return ok
}
