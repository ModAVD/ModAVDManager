package precheck

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"modavd/internal/host"
)

// HostGPUDevices lists physical GPUs for per-instance selection. The Vulkan child is
// reused, and its result is cached in host; a non-Windows host does not probe.
func HostGPUDevices(ctx context.Context) ([]host.GPUDevice, error) {
	if !hostGPUProbeAvailable {
		return nil, errors.ErrUnsupported
	}
	return host.CachedGPUDevices(ctx, probeHostGPUDevices)
}

// FreshHostGPUDevices lists physical GPUs without reusing the settings-page cache.
// The explicit host_gpu launch path calls it so a card disabled or removed since
// the last probe is noticed.
func FreshHostGPUDevices(ctx context.Context) ([]host.GPUDevice, error) {
	if !hostGPUProbeAvailable {
		return nil, errors.ErrUnsupported
	}
	return host.FreshGPUDevices(ctx, probeHostGPUDevices)
}

func probeHostGPUDevices(ctx context.Context) ([]host.GPUDevice, error) {
	res := runVulkanProbeChild(ctx)
	if res.ProbeError != "" {
		return nil, errors.New(res.ProbeError)
	}
	if !res.Loaded {
		if res.Error != "" {
			return nil, fmt.Errorf("无法加载 Vulkan：%s", res.Error)
		}
		return nil, errors.New("这台电脑无法加载 Vulkan 图形组件")
	}
	if res.Result == nil {
		return nil, errors.New("Vulkan 显卡枚举没有返回结果")
	}
	if *res.Result != 0 {
		return nil, fmt.Errorf("Vulkan 显卡枚举失败（VkResult %d）", *res.Result)
	}
	return hostGPUDevicesFromProbe(res), nil
}

type hostGPUEntry struct {
	device        host.GPUDevice
	discriminator string
}

// hostGPUDevicesFromProbe keeps only real integrated/discrete GPUs. Index is
// captured before filtering because it is the engine selector's ordinal.
func hostGPUDevicesFromProbe(res vkProbe) []host.GPUDevice {
	entries := make([]hostGPUEntry, 0, len(res.Devices))
	seen := map[string]bool{}
	for _, d := range res.Devices {
		if d.Type == nil || (*d.Type != vkDeviceTypeIntegrated && *d.Type != vkDeviceTypeDiscrete) {
			continue
		}
		name := strings.TrimSpace(d.Name)
		if name == "" {
			name = fmt.Sprintf("GPU %04X:%04X", d.VendorID, d.DeviceID)
		}
		key := fmt.Sprintf("vk:%04x:%04x:", d.VendorID, d.DeviceID)
		discriminator := fmt.Sprintf("%04x:%04x", d.VendorID, d.DeviceID)
		if d.DeviceUUID != "" {
			key += d.DeviceUUID
			discriminator = d.DeviceUUID
		} else {
			key += "name:" + hex.EncodeToString([]byte(name))
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		entries = append(entries, hostGPUEntry{device: host.GPUDevice{Key: key, Name: name, Index: d.Index}, discriminator: discriminator})
	}
	counts := map[string]int{}
	for _, e := range entries {
		counts[e.device.Name]++
	}
	out := make([]host.GPUDevice, 0, len(entries))
	for i := range entries {
		if counts[entries[i].device.Name] > 1 {
			entries[i].device.Name += " (" + minimalGPUSuffix(entries, i) + ")"
		}
		out = append(out, entries[i].device)
	}
	return out
}

// minimalGPUSuffix appends the shortest tail which distinguishes adapters with
// the same display name. A short UUID tail is used when a UUID is available.
func minimalGPUSuffix(entries []hostGPUEntry, i int) string {
	current := entries[i].discriminator
	for n := 4; n <= len(current); n++ {
		suffix := current[len(current)-n:]
		unique := true
		for j, other := range entries {
			if j != i && other.device.Name == entries[i].device.Name && strings.HasSuffix(other.discriminator, suffix) {
				unique = false
				break
			}
		}
		if unique {
			return suffix
		}
	}
	return entries[i].device.Key
}
