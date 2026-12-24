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
// A preset, Digitalis or linker aliases must also be selected to load the ramdisk.
func stockKernelSUOptIn(in *avd.Instance, settings instsettings.Settings) bool {
	return in.NextPlay() && in.Engine.Runtime().Process == engine.LinuxNextProcess &&
		!settings.Unreadable() && !settings.Invalid(instsettings.KeyNextKernelSU) &&
		settings.Source(instsettings.KeyNextKernelSU) == instsettings.File && settings.NextKernelSU == "on"
}

func launchWithLinker(in *avd.Instance, settings instsettings.Settings) bool {
	return settings.NextLinkerAlias && !settings.Invalid(instsettings.KeyNextLinkerAlias) &&
		settings.Source(instsettings.KeyNextLinkerAlias) == instsettings.File &&
		stockKernelSUOptIn(in, settings) && linkerAliasApplies(in)
}

func launchWithProfile(in *avd.Instance, settings instsettings.Settings) bool {
	if !stockKernelSUOptIn(in, settings) {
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
	if !stockKernelSUOptIn(in, settings) {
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
	return stockKernelSUOptIn(in, settings) &&
		!settings.Invalid(instsettings.KeyNextTranslator) && settings.Source(instsettings.KeyNextTranslator) == instsettings.File &&
		settings.NextTranslator == "digitalis"
}

// Stage every selected module before the single allowed cold restart.
// Report the first module that requested it, or an empty reason when ready.
func (m *Manager) prepareStockModules(ctx context.Context, in *avd.Instance, settings instsettings.Settings) (string, error) {
	profile, dir, err := m.nextKernelSU()
	if err != nil {
		return "", err
	}
	g := m.guestIO(ctx, in.Index)
	guest := ksu.GuestIO{Shell: g.shell, ADB: g.adb}
	trace := ksuTraceOf(bootTiming(ctx))
	var reason string
	if launchWithDigitalis(in, settings) {
		restart, err := ksu.EnsureDigitalis(guest, profile, dir, trace, m.Root.EngineEmulatorDir())
		if err != nil {
			return "", errs.Wrap(errs.LaunchFailed, err, "Digitalis 未就绪："+err.Error()).WithAdvice(digitalisAdvice)
		}
		if restart {
			reason = digitalisRestartReason
		}
	}
	if launchWithLinker(in, settings) {
		restart, err := m.ksuService().EnsureStockLinker(ctx, in)
		if err != nil {
			return "", errs.WithBootResult(
				errs.Wrap(errs.LaunchFailed, err, "新引擎 linker64 符号别名初始化失败："+err.Error()).
					WithAdvice("请将 next_linker_alias 设为 false 后冷启动"),
				errs.BootResultKernelSUSetupFailed)
		}
		if !restart {
			m.Log.Infof("实例 %d 已在 zygote64 中验证 linker64 符号别名", in.Index)
		} else if reason == "" {
			reason = linkerRestartReason
		}
	}
	if !launchWithProfile(in, settings) {
		return reason, nil
	}
	profileRestart, err := ksu.EnsureStockProfile(guest, profile, dir, trace)
	if err != nil {
		return "", errs.WithBootResult(
			errs.Wrap(errs.LaunchFailed, err, "新引擎 KernelSU 初始化失败："+err.Error()),
			errs.BootResultKernelSUSetupFailed)
	}
	if profileRestart {
		if reason == "" {
			reason = profileRestartReason
		}
		return reason, nil
	}
	selected, ok := avd.LookupDeviceProfile(in.DeviceProfile())
	if !ok || !m.bootModelMatches(ctx, in, selected) {
		return "", errs.WithBootResult(
			errs.Newf(errs.LaunchFailed, "实例 %d：Android 未应用所选机型 %s，请检查 KernelSU 或恢复默认后冷启动", in.Index, in.DeviceProfile()),
			errs.BootResultKernelSUSetupFailed)
	}
	return reason, nil
}

const profileRestartReason = "linux-device-profile"
const linkerRestartReason = "linux-linker-alias"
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
