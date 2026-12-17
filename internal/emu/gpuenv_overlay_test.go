//go:build !darwin

package emu

import (
	"os"
	"runtime"
	"slices"
	"testing"
)

// Exercise the same manifest policy as the Windows launcher without a Vulkan
// driver. The Windows emulatorEnv test covers the assembled process environment.
func TestRTSSVulkanLayerDefault(t *testing.T) {
	const key = "DISABLE_RTSS_LAYER"
	for _, name := range []string{key, "MODAVD_DISABLE_VULKAN_OVERLAYS", "ANDROID_EMU_RENDERDOC", "VK_INSTANCE_LAYERS",
		"VK_LOADER_LAYERS_ENABLE", "VK_LOADER_LAYERS_ALLOW", "VK_LOADER_LAYERS_DISABLE"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Contains(vulkanOverlayEnv(), key+"=1") {
		t.Fatal("RTSS Vulkan layer not disabled by default")
	}
	if _, ok := os.LookupEnv(key); ok {
		t.Error("default leaked into the manager's process environment")
	}
	if runtime.GOOS != "windows" && slices.Contains(emulatorGPUEnv("cache"), key+"=1") {
		t.Error("RTSS Vulkan default was added to a non-Windows emulator launch")
	}
	for _, value := range []string{"0", ""} {
		t.Setenv(key, value)
		if slices.Contains(vulkanOverlayEnv(), key+"=1") {
			t.Errorf("manager would replace explicitly set %s=%q", key, value)
		}
	}
}
