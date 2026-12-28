package emu

import (
	"errors"
	"testing"

	"modavd/internal/host"
	"modavd/internal/instsettings"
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
