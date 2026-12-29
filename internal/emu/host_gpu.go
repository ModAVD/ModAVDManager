package emu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/precheck"
	"modavd/internal/host"
	"modavd/internal/instsettings"
)

// hostGPUSelectEnv is the engine's GPU selector. Its value is the ordinal in
// the complete Vulkan physical-device enumeration, not the picker's ordinal.
const hostGPUSelectEnv = "ANDROID_EMU_VK_SELECT_GPU"

// hostGPUFreshDevices is the launch path's probe. Tests replace it to avoid the
// real Vulkan probe; production always runs a fresh one.
var hostGPUFreshDevices = precheck.FreshHostGPUDevices

func (m *Manager) setHostGPU(in *avd.Instance, value string) error {
	lock, err := m.watchStartLock(in.Index)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	path := instsettings.Path(in.Dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = instsettings.Template(in.Engine)
	} else if err != nil {
		return err
	}
	updated, err := instsettings.WithHostGPU(data, value)
	if err != nil {
		return err
	}
	return contract.WriteFileReplace(path, updated, fmt.Sprint(os.Getpid()))
}

// hostGPUEnvFromProbe maps an explicit saved stable key to the engine's raw
// Vulkan ordinal. Auto is deliberately empty: it leaves the inherited
// environment alone, including a host-level ANDROID_EMU_VK_SELECT_GPU.
func hostGPUEnvFromProbe(value string, devices []host.GPUDevice, probeErr error) []string {
	if value == "" || value == instsettings.AutoValue || probeErr != nil {
		return nil
	}
	for _, d := range devices {
		if d.Key == value {
			return []string{hostGPUSelectEnv + "=" + strconv.Itoa(d.Index)}
		}
	}
	return nil
}

// HostGPUSupported reports whether this host exposes the Windows GPU picker.
func HostGPUSupported() bool { return requireWindows() == nil }

// HostGPUDevices is the UI-facing enumeration entry point. It stays in emu so
// front ends reach the Vulkan probe through the engine boundary.
func HostGPUDevices(ctx context.Context) ([]host.GPUDevice, error) {
	return precheck.HostGPUDevices(ctx)
}

// hostGPULaunchEnv resolves an explicit saved key against a fresh probe: the
// settings-page cache may still list a card that has since been disabled or removed.
func (m *Manager) hostGPULaunchEnv(ctx context.Context, value string) []string {
	if value == "" || value == instsettings.AutoValue {
		return nil
	}
	if requireWindows() != nil {
		m.Log.Warnf("按实例选择显卡仅支持 Windows，本次启动按自动选择")
		return nil
	}
	devices, err := hostGPUFreshDevices(ctx)
	env := hostGPUEnvFromProbe(value, devices, err)
	if err != nil {
		m.Log.Warnf("无法确认已保存的显卡当前是否可用，本次启动按自动选择：%v", err)
	} else if len(env) == 0 {
		m.Log.Warnf("已保存的显卡当前不可用，本次启动按自动选择")
	}
	return env
}
