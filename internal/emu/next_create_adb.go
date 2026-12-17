package emu

import (
	"context"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/host"
)

// On a fresh Play image system_server can start adbd with USB still at mtp.
// sys.boot_completed is already 1. Switching to adb then kills that adbd and
// its shells, sometimes in the middle of pulling linker64 or installing the
// module. Probe only: after an install has started it is unsafe to replay it.
const nextCreateADBProbe = `getprop sys.boot_completed && cat /proc/sys/kernel/random/boot_id &&
cfg=$(getprop sys.usb.config) && state=$(getprop sys.usb.state) && echo "usb=$cfg/$state"`

// nextCreateNeedsADB limits the first-boot probe to fresh rooted Play
// create launches, not normal starts, adoption or the post-install reboot.
func nextCreateNeedsADB(opt StartOptions, mode bootSetup, inst *avd.Instance, kernelSU string) bool {
	return opt.creating && !opt.nextRestarted && mode == setupLaunched && inst.NextPlay() && kernelSU != "off"
}

// The boot completion probe may have used the last of the launch budget.
// Allow at least one private ADB probe, but never use the full boot timeout.
func nextCreateADBBudget(remaining time.Duration) time.Duration {
	return min(max(remaining, statusAdbTimeout), adbAfterBootWait)
}

type nextCreateTransport struct {
	bootID  string
	sawNone bool
}

func hasUSBADB(value string) bool {
	for function := range strings.SplitSeq(value, ",") {
		if function == "adb" {
			return true
		}
	}
	return false
}

// USB readiness is a timing hint, not proof of installation. In particular,
// a long mtp-only phase is not proof the first USB switch is done. A brief
// none reset needs a second successful reading on the same boot to pass.
func (s *nextCreateTransport) observe(r adb.Result) (ready, replaced bool) {
	sawNone := s.sawNone
	s.sawNone = false // an interrupted or partial probe breaks continuity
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
	if !ok || !pair {
		return false, false
	}
	if hasUSBADB(cfg) && hasUSBADB(state) {
		return true, false
	}
	s.sawNone = cfg == "none" && state == "none"
	return s.sawNone && sawNone, false
}

// Called with the boot lock held, before any first-boot setup. Keep
// the same QEMU and reject evidence that its guest boot was replaced.
func (m *Manager) waitNextCreateADB(parent context.Context, i int, q host.Process, remaining time.Duration, heartbeat func(host.Process)) error {
	ctx, cancel := context.WithTimeout(parent, nextCreateADBBudget(remaining))
	defer cancel()
	serial := m.Root.Ports().Serial(i)
	var transport nextCreateTransport
	var lastRegister time.Time
	checkProcess := func() error {
		if context.Cause(parent) == errBootStopped || m.bootStopped(i, q) {
			return errBootStopped
		}
		if q.PID == 0 || q.Created == 0 || !q.Alive() {
			return errs.Newf(errs.LaunchFailed, "实例 %d 的模拟器（pid %d）已不在运行", i, q.PID)
		}
		return nil
	}
	for ctx.Err() == nil {
		if err := checkProcess(); err != nil {
			return err
		}
		if heartbeat != nil {
			heartbeat(q)
		}
		r := m.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: statusAdbTimeout, TotalTimeout: true}, "shell", nextCreateADBProbe)
		if err := ctxErr(parent); err != nil {
			return err
		}
		if err := checkProcess(); err != nil {
			return err
		}
		ready, replaced := transport.observe(r)
		if replaced {
			return errs.Newf(errs.LaunchFailed, "实例 %d 在初始化前重新启动，请重试", i)
		}
		if ready {
			return nil
		}
		if ctx.Err() != nil {
			break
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
	if err := checkProcess(); err != nil {
		return err
	}
	// Some images never publish a matching USB state over a working private
	// connection. This deadline only ends the readiness hint. The subsequent
	// first-boot commands keep their own identity, result and content checks.
	m.Log.Warnf("实例 %d 已开机，但等待初始化前的私有 adb 连接稳定超时；继续正常初始化", i)
	return nil
}
