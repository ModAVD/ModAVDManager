package ksu

import (
	"context"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/guestfix"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/kernelsu"
)

// Auto means stock on Linux, even when the optional files have been installed.
// A preset, CPU or GPU names, Digitalis or linker aliases must also be selected to load the ramdisk.
func stockKernelSUOptIn(in *avd.Instance, settings instsettings.Settings) bool {
	return in.NextPlay() && in.Engine.Runtime().Process == engine.LinuxNextProcess &&
		!settings.Unreadable() && !settings.Invalid(instsettings.KeyNextKernelSU) &&
		settings.Source(instsettings.KeyNextKernelSU) == instsettings.File && settings.NextKernelSU == "on"
}

// StockModules is the set of optional modules selected for a Linux Next boot.
type StockModules struct {
	bundle                     *digitalisBundle
	Profile, Digitalis, Linker bool // Profile: the device model, the CPU and GPU names or both
}

func (m StockModules) Any() bool { return m.Profile || m.Digitalis || m.Linker }

// SelectStockModules uses the same opt-in rules for the ramdisk and for guest setup.
func SelectStockModules(in *avd.Instance, settings instsettings.Settings) StockModules {
	if !stockKernelSUOptIn(in, settings) {
		return StockModules{}
	}
	_, profile := avd.LookupDeviceProfile(in.DeviceProfile())
	return StockModules{
		Profile: profile || in.DeviceNames().HasValues(),
		Digitalis: !settings.Invalid(instsettings.KeyNextTranslator) &&
			settings.Source(instsettings.KeyNextTranslator) == instsettings.File && settings.NextTranslator == "digitalis",
		Linker: settings.NextLinkerAlias && !settings.Invalid(instsettings.KeyNextLinkerAlias) &&
			settings.Source(instsettings.KeyNextLinkerAlias) == instsettings.File && guestfix.LinkerApplies(in),
	}
}

const DigitalisAdvice = "请检查 engine-next/digitalis 下的组件，或将 next_translator 改为 google 后冷启动"

// PrepareStockModules stages all selected modules before the single allowed cold restart.
// Report the first module that requested it, or an empty reason when ready.
func (s Service) PrepareStockModules(ctx context.Context, in *avd.Instance, modules StockModules) (string, error) {
	profile, dir, err := s.NextKernelSU()
	if err != nil {
		return "", err
	}
	guest := s.linkerIO(ctx, in).GuestIO
	trace := s.traceOf(ctx)
	var reason string
	if modules.Digitalis {
		s.warnCustomDigitalis(in.Index, modules.bundle)
		restart, err := modules.bundle.ensureDigitalis(guest, profile, dir, trace)
		if err != nil {
			e := errs.WrapCause(errs.LaunchFailed, err, "Digitalis 转译组件未能就绪：%s")
			if e.Advice == "" {
				e.Advice = DigitalisAdvice
			} else if !strings.Contains(e.Advice, "next_translator") {
				fallback := "或将 next_translator 改为 google 后冷启动"
				e.Advice += "；" + fallback
			}
			return "", e
		}
		if restart {
			reason = digitalisRestartReason
		}
	}
	if modules.Linker {
		restart, err := s.EnsureStockLinker(ctx, in)
		if err != nil {
			e := errs.WrapCause(errs.LaunchFailed, err, "新引擎未能应用所选的程序兼容性设置：%s")
			if e.Advice == "" {
				e.Advice = "请将 next_linker_alias 设为 false 后冷启动"
			} else {
				fallback := "或将 next_linker_alias 设为 false 后冷启动"
				e.Advice += "；" + fallback
			}
			return "", errs.WithBootResult(e, errs.BootResultKernelSUSetupFailed)
		}
		if !restart {
			s.Log.Infof("实例 %d 已在 zygote64 中验证 linker64 符号别名", in.Index)
		} else if reason == "" {
			reason = linkerRestartReason
		}
	}
	if !modules.Profile {
		return reason, nil
	}
	selected, ok := avd.LookupDeviceProfile(in.DeviceProfile())
	names := in.DeviceNames()
	for _, module := range []struct {
		enabled bool
		ensure  func(GuestIO, kernelsu.Profile, string, Trace) (bool, error)
	}{{ok, EnsureStockProfile}, {names.HasValues(), EnsureDeviceNames}} {
		if !module.enabled {
			continue
		}
		staged, err := module.ensure(guest, profile, dir, trace)
		if err != nil {
			return "", errs.WithBootResult(
				errs.WrapCause(errs.LaunchFailed, err, "新引擎未能完成 KernelSU 初始化：%s"),
				errs.BootResultKernelSUSetupFailed)
		}
		if staged && reason == "" {
			reason = profileRestartReason
		}
	}
	if reason != "" {
		return reason, nil
	}
	if name := s.missingBootName(ctx, in); name != "" {
		return "", errs.WithBootResult(errs.Newf(errs.LaunchFailed, "实例 %d 未应用 CPU 或 GPU 名称（%s），请检查 KernelSU 和 ANGLE，或清空名称后冷启动", in.Index, name), errs.BootResultKernelSUSetupFailed)
	}
	if ok && !s.bootModelMatches(ctx, in, selected) {
		return "", errs.WithBootResult(
			errs.Newf(errs.LaunchFailed, "实例 %d：Android 未应用所选机型 %s，请检查 KernelSU 或恢复默认后冷启动", in.Index, in.DeviceProfile()),
			errs.BootResultKernelSUSetupFailed)
	}
	return reason, nil
}

const profileRestartReason = "linux-device-profile"
const linkerRestartReason = "linux-linker-alias"
const digitalisRestartReason = "linux-digitalis"

// IsStockRestart identifies cold restarts that need a launcher port handoff.
func IsStockRestart(reason string) bool {
	return reason == profileRestartReason || reason == digitalisRestartReason || reason == linkerRestartReason
}

// WaitStockRestartPorts lets the Preview launcher release the console after QEMU exits.
// The regular launch preflight handles ports still in use after the grace period.
func WaitStockRestartPorts(ctx context.Context, console int, busy func([]int) ([]int, error)) error {
	ports := []int{console, console + 1, console + 2}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := contract.CtxErr(ctx); err != nil {
			return err
		}
		occupied, err := busy(ports)
		if err != nil || len(occupied) == 0 {
			return err
		}
		select {
		case <-ctx.Done():
			return contract.CtxErr(ctx)
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}
