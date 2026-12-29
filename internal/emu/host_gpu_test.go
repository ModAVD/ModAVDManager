package emu

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"

	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
)

func TestHostGPUEnvFromProbeUsesRawVulkanIndex(t *testing.T) {
	key := "vk:10de:28e0:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	devices := []host.GPUDevice{{Key: "vk:8086:a788:other", Index: 0}, {Key: key, Index: 3}}
	if got := hostGPUEnvFromProbe(key, devices, nil); len(got) != 1 || got[0] != "ANDROID_EMU_VK_SELECT_GPU=3" {
		t.Fatalf("explicit = %v", got)
	}
	for _, value := range []string{"", instsettings.AutoValue} {
		if got := hostGPUEnvFromProbe(value, devices, errors.New("probe failed")); got != nil {
			t.Fatalf("auto %q = %v", value, got)
		}
	}
	if got := hostGPUEnvFromProbe(key, nil, errors.New("probe failed")); got != nil {
		t.Fatalf("failed probe = %v", got)
	}
	if got := hostGPUEnvFromProbe(key, devices[:1], nil); got != nil {
		t.Fatalf("missing key = %v", got)
	}
}

func TestHostGPUExplicitLaunchUsesFreshProbe(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("按实例选择显卡仅支持 Windows")
	}
	const oldKey = "vk:10de:28e0:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const newKey = "vk:8086:a788:" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	ctx := context.Background()
	if _, err := host.CachedGPUDevices(ctx, func(context.Context) ([]host.GPUDevice, error) {
		return []host.GPUDevice{{Key: oldKey, Name: "Removed card", Index: 3}}, nil
	}); err != nil {
		t.Fatalf("seed GPU cache: %v", err)
	}
	previous := hostGPUFreshDevices
	t.Cleanup(func() { hostGPUFreshDevices = previous })
	hostGPUFreshDevices = func(ctx context.Context) ([]host.GPUDevice, error) {
		return host.FreshGPUDevices(ctx, func(context.Context) ([]host.GPUDevice, error) {
			return []host.GPUDevice{{Key: newKey, Name: "Current card", Index: 0}}, nil
		})
	}
	var warnings []string
	m := &Manager{Log: logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	})}
	if env := m.hostGPULaunchEnv(ctx, oldKey); env != nil {
		t.Fatalf("explicit launch env = %v, want auto fallback", env)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "已保存的显卡当前不可用") {
		t.Fatalf("warnings = %q", warnings)
	}
}
