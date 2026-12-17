// Copyright 2026 jinghero
package emu

import (
	"os"
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestEmulatorEnvVulkanOverlays(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := New(r, logx.Nop())
	launch := func() []string { return mustEmulatorEnv(t, m, engine.Classic, 0, r.ShaderCacheDir()) }
	disable := []string{
		"DISABLE_VULKAN_OBS_CAPTURE", "DISABLE_RTSS_LAYER", "HEYBOX_OVERLAY_VK_DISABLE",
		"DISABLE_VK_LAYER_TENCENT_wegame_cross_overlay_1",
		"EOS_OVERLAY_DISABLE_VULKAN_WIN64", "DISABLE_VK_LAYER_VALVE_steam_overlay_1",
	}
	custom := []string{"ANDROID_EMU_RENDERDOC", "VK_INSTANCE_LAYERS", "VK_LOADER_LAYERS_ENABLE",
		"VK_LOADER_LAYERS_ALLOW", "VK_LOADER_LAYERS_DISABLE"}
	for _, key := range slices.Concat(disable, custom, []string{"MODAVD_DISABLE_VULKAN_OVERLAYS",
		"EOS_OVERLAY_ENABLE_VULKAN_WIN64", "ENABLE_VK_LAYER_VALVE_steam_overlay_1"}) {
		t.Setenv(key, "") // restore the original value at cleanup, even if it was empty
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}

	env := launch()
	for _, key := range disable {
		if got, ok := lastEnv(env, key); !ok || got != "1" {
			t.Errorf("emulator missing %s=1", key)
		}
		if _, ok := lastEnv(m.ADB.Env(), key); ok {
			t.Errorf("%s leaked to adb", key)
		}
		if _, ok := os.LookupEnv(key); ok {
			t.Errorf("%s leaked to manager", key)
		}
	}
	// Next uses the same narrowly scoped default, before its extra environment is added.
	next := mustEmulatorEnv(t, m, engine.Next, 0, r.ShaderCacheDir())
	if got, ok := lastEnv(next, "DISABLE_RTSS_LAYER"); !ok || got != "1" {
		t.Errorf("Next emulator missing DISABLE_RTSS_LAYER=1: %q (%v)", got, ok)
	}
	if _, ok := lastEnv(env, "VK_LOADER_LAYERS_DISABLE"); ok {
		t.Error("GPU selection must still see driver layers")
	}

	for _, key := range append(custom, "MODAVD_DISABLE_VULKAN_OVERLAYS") {
		t.Run(key, func(t *testing.T) {
			value := "VK_LAYER_KHRONOS_validation"
			if key == "MODAVD_DISABLE_VULKAN_OVERLAYS" {
				value = "0"
			}
			t.Setenv(strings.ToLower(key), value)
			env := launch()
			if got, ok := lastEnv(env, key); !ok || got != value {
				t.Errorf("%s was overridden", key)
			}
			for _, k := range disable {
				if _, ok := lastEnv(env, k); ok {
					t.Errorf("%s set despite %s", k, key)
				}
			}
		})
	}

	t.Setenv("disable_vulkan_obs_capture", "custom")
	t.Setenv("disable_rtss_layer", "0")
	t.Setenv("heybox_overlay_vk_disable", "")
	t.Setenv("EOS_OVERLAY_ENABLE_VULKAN_WIN64", "1")
	t.Setenv("ENABLE_VK_LAYER_VALVE_steam_overlay_1", "1")
	env = launch()
	for key, want := range map[string]string{
		"DISABLE_VULKAN_OBS_CAPTURE": "custom", "DISABLE_RTSS_LAYER": "0", "HEYBOX_OVERLAY_VK_DISABLE": "",
		"DISABLE_VK_LAYER_TENCENT_wegame_cross_overlay_1": "1",
	} {
		if got, ok := lastEnv(env, key); !ok || got != want {
			t.Errorf("%s = %q (%v), want %q", key, got, ok, want)
		}
	}
	for _, key := range []string{"EOS_OVERLAY_DISABLE_VULKAN_WIN64", "DISABLE_VK_LAYER_VALVE_steam_overlay_1"} {
		if _, ok := lastEnv(env, key); ok {
			t.Errorf("%s overrides an explicit enable", key)
		}
	}
}
