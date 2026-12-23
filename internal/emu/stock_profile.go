package emu

import (
	"context"
	"os"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/ksu"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
)

// Auto means stock on Linux, even when the optional files have been installed.
func stockProfileOptIn(in *avd.Instance, settings instsettings.Settings) bool {
	return in.NextPlay() && in.Engine.Runtime().Setup == engine.SetupStock &&
		!settings.Unreadable() && !settings.Invalid(instsettings.KeyNextKernelSU) &&
		settings.Source(instsettings.KeyNextKernelSU) == instsettings.File && settings.NextKernelSU == "on"
}

func launchWithProfile(in *avd.Instance, settings instsettings.Settings) bool {
	if !stockProfileOptIn(in, settings) {
		return false
	}
	_, known := avd.LookupDeviceProfile(in.DeviceProfile())
	return known
}

func (m *Manager) deviceProfilesAvailable(in *avd.Instance) bool {
	if in.Engine.Runtime().Setup != engine.SetupStock {
		return nextServicesAvailable(in)
	}
	settings, _ := instsettings.Load(in.Dir, os.Getenv)
	if !stockProfileOptIn(in, settings) {
		return false
	}
	p, dir, err := m.nextKernelSU()
	if err != nil {
		return false
	}
	for _, file := range p.Files {
		if !file.IsManager {
			if _, err := p.ReadVerified(dir, file.Name); err != nil {
				return false
			}
		}
	}
	return true
}

const digitalisAdvice = "请检查 engine-next/digitalis 下的组件，或将 next_translator 改为 google 后冷启动"

func launchWithDigitalis(in *avd.Instance, settings instsettings.Settings) bool {
	return stockProfileOptIn(in, settings) && in.Engine.Runtime().Process == engine.LinuxNextProcess &&
		!settings.Invalid(instsettings.KeyNextTranslator) && settings.Source(instsettings.KeyNextTranslator) == instsettings.File &&
		settings.NextTranslator == "digitalis"
}

func (m *Manager) prepareStockModules(ctx context.Context, in *avd.Instance, settings instsettings.Settings) (bool, error) {
	profile, dir, err := m.nextKernelSU()
	if err != nil {
		return false, err
	}
	g := m.guestIO(ctx, in.Index)
	guest := ksu.GuestIO{Shell: g.shell, ADB: g.adb}
	trace := ksuTraceOf(bootTiming(ctx))
	var restart bool
	if launchWithDigitalis(in, settings) {
		restart, err = ksu.EnsureDigitalis(guest, profile, dir, trace, m.Root.EngineEmulatorDir())
		if err != nil {
			return false, errs.Wrap(errs.LaunchFailed, err, "Digitalis 未就绪："+err.Error()).WithAdvice(digitalisAdvice)
		}
	}
	if !launchWithProfile(in, settings) {
		return restart, nil
	}
	profileRestart, err := ksu.EnsureStockProfile(guest, profile, dir, trace)
	if err != nil {
		return false, errs.WithBootResult(
			errs.Wrap(errs.LaunchFailed, err, "新引擎 KernelSU 初始化失败："+err.Error()),
			errs.BootResultKernelSUSetupFailed)
	}
	if profileRestart {
		return true, nil
	}
	selected, ok := avd.LookupDeviceProfile(in.DeviceProfile())
	if !ok || !m.bootModelMatches(ctx, in, selected) {
		return false, errs.WithBootResult(
			errs.Newf(errs.LaunchFailed, "实例 %d：Android 未应用所选机型 %s，请检查 KernelSU 或恢复默认后冷启动", in.Index, in.DeviceProfile()),
			errs.BootResultKernelSUSetupFailed)
	}
	return restart, nil
}

const profileRestartReason = "linux-device-profile"
const digitalisRestartReason = "linux-digitalis"

// The Preview launcher may still own the console briefly after QEMU exits.
// Allow it to finish. The regular launch preflight remains authoritative
// for errors and for ports still in use after this bounded grace period.
func waitProfilePorts(ctx context.Context, console int, busy func([]int) ([]int, error)) error {
	ports := []int{console, console + 1, console + 2}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		occupied, err := busy(ports)
		if err != nil || len(occupied) == 0 {
			return err
		}
		if !sleepOrDone(ctx, 100*time.Millisecond) {
			return ctxErr(ctx)
		}
	}
	return nil
}
