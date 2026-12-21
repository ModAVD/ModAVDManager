package emu

import (
	"context"
	"slices"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
)

type DeviceOptions struct {
	DeviceProfiles   []avd.DeviceProfile `json:"device_profiles"`
	ProfileAvailable bool                `json:"profile_available"`
}

func (m *Manager) DeviceOptions(_ context.Context, i int) (*DeviceOptions, error) {
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	if in.Engine != engine.Next {
		return nil, errs.New(errs.Unsupported, "机型预设仅适用于新引擎")
	}
	return &DeviceOptions{DeviceProfiles: avd.DeviceProfiles(), ProfileAvailable: m.deviceProfilesAvailable(in)}, nil
}

// A successful module install does not imply its early boot hook ran.
func (m *Manager) checkBootModel(ctx context.Context, in *avd.Instance) {
	p, ok := avd.LookupDeviceProfile(in.DeviceProfile())
	if !ok {
		return
	}
	if !m.bootModelMatches(ctx, in, p) {
		m.Log.Warnf("实例 %d：Android 未应用所选机型 %s，请检查 KernelSU 或恢复默认后冷启动", in.Index, p.ID)
	}
}

func (m *Manager) bootModelMatches(ctx context.Context, in *avd.Instance, p avd.DeviceProfile) bool {
	r := m.shell(ctx, in.Index, "getprop ro.product.manufacturer; getprop ro.product.brand; getprop ro.product.model", 0)
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(r.Out, "\r", "")), "\n")
	return r.Code == 0 && slices.Equal(lines, []string{p.Manufacturer, p.Brand, p.Model})
}
