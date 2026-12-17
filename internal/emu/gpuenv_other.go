//go:build !darwin

package emu

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const hideRebar = "1"

func emulatorGPUEnv(shaderCache string) []string {
	env := []string{
		"__GL_SHADER_DISK_CACHE=1",
		"__GL_SHADER_DISK_CACHE_PATH=" + shaderCache,
		"__GL_SHADER_DISK_CACHE_SKIP_CLEANUP=1",
		"ANDROID_EMU_VK_HIDE_REBAR=" + hideRebar,
	}
	if runtime.GOOS == "windows" {
		env = append(env, vulkanOverlayEnv()...)
	}
	return env
}

// The emulator probes the GPU before gfxstream sets VK_LOADER_LAYERS_DISABLE (ModAVD/ModAVD#353).
// Use only the overlays' manifest switches here. Moving gfxstream's ~implicit~ to process startup would
// also remove driver layers such as NV_optimus from GPU selection. Leave custom layer setups alone.
func vulkanOverlayEnv() []string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MODAVD_DISABLE_VULKAN_OVERLAYS"))) {
	case "0", "off", "false", "no":
		return nil
	}
	configured := func(key string) bool {
		_, set := os.LookupEnv(key)
		return set
	}
	for _, key := range []string{"ANDROID_EMU_RENDERDOC", "VK_INSTANCE_LAYERS", "VK_LOADER_LAYERS_ENABLE",
		"VK_LOADER_LAYERS_ALLOW", "VK_LOADER_LAYERS_DISABLE"} {
		if configured(key) {
			return nil
		}
	}
	var env []string
	for _, layer := range []struct{ disable, enable string }{
		{"DISABLE_VULKAN_OBS_CAPTURE", ""},
		{"DISABLE_RTSS_LAYER", ""},
		{"HEYBOX_OVERLAY_VK_DISABLE", ""},
		{"DISABLE_VK_LAYER_TENCENT_wegame_cross_overlay_1", ""},
		{"EOS_OVERLAY_DISABLE_VULKAN_WIN64", "EOS_OVERLAY_ENABLE_VULKAN_WIN64"},
		{"DISABLE_VK_LAYER_VALVE_steam_overlay_1", "ENABLE_VK_LAYER_VALVE_steam_overlay_1"},
	} {
		// A manifest's disable_environment takes precedence over its enable_environment.
		if configured(layer.disable) || (layer.enable != "" && configured(layer.enable)) {
			continue
		}
		env = append(env, layer.disable+"=1")
	}
	return env
}

func emulatorLogPath(dir, name string) (string, error) {
	return filepath.Join(dir, name+"-"+time.Now().Format("20060102-150405")+".log"), nil
}
