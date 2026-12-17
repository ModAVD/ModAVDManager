package emu

import (
	"context"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/errs"
	"modavd/internal/host"
)

// On a fresh Play image system_server can start adbd with USB still at mtp.
// sys.boot_completed is already 1. Switching to adb then kills that adbd and
// its shells, sometimes in the middle of pulling linker64 or installing the
// module. Probe only: after an install has started it is unsafe to replay it.
const nextCreateADBProbe = `getprop sys.boot_completed && cat /proc/sys/kernel/random/boot_id &&
cfg=$(getprop sys.usb.config) && state=$(getprop sys.usb.state) && echo "usb=$cfg/$state"`

type nextCreateTransport struct {
	bootID string
	usb    string
	since  time.Time
}

// USB readiness is a timing hint, not proof of a successful installation.
// TCP-only devices need not advertise "adb". Let a persistent mtp-only
// configuration proceed after uninterrupted replies beyond the 20.1 s
// transition seen on a real first boot. The brief none reset must also
// survive a second probe before we can treat it as a non-USB transport.
func (s *nextCreateTransport) observe(r adb.Result, now time.Time) (ready, replaced bool) {
	prev, since := s.usb, s.since
	s.since = time.Time{} // an interrupted or partial probe breaks continuity
	lines := outputLines(r.Out)
	if r.Code != 0 || len(lines) != 3 || lines[0] != "1" || !isUUID(lines[1]) {
		return false, false
	}
	if s.bootID != "" && s.bootID != lines[1] {
		return false, true
	}
	s.bootID = lines[1]
	usb, ok := strings.CutPrefix(lines[2], "usb=")
	cfg, state, pair := strings.Cut(usb, "/")
	if !ok || !pair || cfg != state {
		return false, false
	}
	if cfg != "mtp" && cfg != "none" {
		return true, false
	}
	if cfg != prev || since.IsZero() {
		s.usb, s.since = cfg, now
		return false, false
	}
	s.since = since
	return cfg == "none" || now.Sub(since) >= 30*time.Second, false
}

// Called with the boot lock held, before any first-boot setup. The same
// QEMU and guest boot must answer across a transient private ADB loss.
func (m *Manager) waitNextCreateADB(parent context.Context, i int, q host.Process, remaining time.Duration) error {
	ctx, cancel := context.WithTimeout(parent, min(remaining, adbAfterBootWait))
	defer cancel()
	serial := m.Root.Ports().Serial(i)
	var transport nextCreateTransport
	var lastRegister time.Time
	for ctx.Err() == nil {
		if q.PID == 0 || q.Created == 0 || !q.Alive() {
			return errBootStopped
		}
		r := m.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: statusAdbTimeout, TotalTimeout: true}, "shell", nextCreateADBProbe)
		if ctx.Err() != nil {
			break
		}
		if !q.Alive() || m.bootStopped(i, q) {
			return errBootStopped
		}
		ready, replaced := transport.observe(r, time.Now())
		if replaced {
			return errs.Newf(errs.LaunchFailed, "实例 %d 在初始化前重新启动，请重试", i)
		}
		if ready {
			return nil
		}
		if r.Code != 0 && adb.DeviceMissing(serial, r.Out) && time.Since(lastRegister) >= bootRegisterEvery {
			lastRegister = time.Now()
			if registerBooted(ctx, m, i) {
				continue
			}
		}
		if !sleepOrDone(ctx, bootPollInterval) {
			break
		}
	}
	if err := ctxErr(parent); err != nil {
		return err
	}
	return errs.Newf(errs.Timeout, "实例 %d 已开机，但等待初始化前的私有 adb 连接稳定超时", i)
}
