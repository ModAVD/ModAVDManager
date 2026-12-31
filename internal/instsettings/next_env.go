package instsettings

import "modavd/internal/engine"

// nextEnv lists the switches of the new engine and its window that those programs read as environment variables. People
// set them in modavd.toml only: neither the documentation nor a message asks anyone to set a variable.
var nextEnv = []struct {
	key, env string
	on, off  string // the values passed; "": pass nothing, the program's own default is on
	window   bool   // for the window program, not the engine
	value    func(Settings) string
}{
	// goldfish emulator/launcher ShouldSkipGpuChecks
	{key: KeyNextGPUCheck, env: "ANDROID_EMU_SKIP_GPU_CHECKS", on: "0", off: "1", value: func(s Settings) string { return s.NextGPUCheck }},
	// qemu 0009, 0007
	{key: KeyNextCPUXSave, env: "ANDROID_EMU_WHPX_KEEP_XSAVE", on: "1", off: "0", value: func(s Settings) string { return s.NextCPUXSave }},
	{key: KeyNextCPUInvTSC, env: "ANDROID_EMU_WHPX_INVTSC", on: "1", off: "0", value: func(s Settings) string { return s.NextCPUInvariantTSC }},
	// gfxstream 0005: a number of microseconds, 0 turns it off
	{key: KeyNextGPULowLat, env: "ANDROID_EMU_ASG_AWAKE_SPIN_US", off: "0", value: func(s Settings) string { return s.NextGPULowLatency }},
	// window 0249; "1" would also force it where the window turns it off by itself, so on passes nothing
	{key: KeyNextWindowGPU, env: "MODAVD_WINDOW_GPU", off: "0", window: true, value: func(s Settings) string { return s.NextWindowGPU }},
	// gfxstream: ASTC textures stored as BC7 (3) or decoded to RGBA8 (0)
	{key: KeyNextTexCompress, env: "ANDROID_EMU_VK_ASTC_BC3", on: "3", off: "0", value: func(s Settings) string { return s.NextTextureCompression }},
	{key: KeyNextVRAMGuard, env: "ANDROID_EMU_VK_VRAM_GUARD", on: "1", off: "0", value: func(s Settings) string { return s.NextVRAMGuard }},
}

// NextEngineEnv is what the settings add to the new engine's environment.
func (s Settings) NextEngineEnv() []string { return s.nextEnviron(false) }

// NextWindowEnv is what the settings add to the environment of the new engine's window.
func (s Settings) NextWindowEnv() []string { return s.nextEnviron(true) }

// nextEnviron passes a switch only when the file sets it. At auto a variable someone set before these switches existed
// still reaches the engine, so an update does not undo what made their instances start.
func (s Settings) nextEnviron(window bool) []string {
	var env []string
	for _, e := range nextEnv {
		if e.window != window || s.Source(e.key) == Auto {
			continue
		}
		if e.key == KeyNextVRAMGuard && engine.Next.Runtime().Process != engine.WindowsNextProcess {
			continue
		}
		value := e.on
		if e.value(s) == "off" {
			value = e.off
		}
		if value != "" {
			env = append(env, e.env+"="+value)
		}
	}
	return env
}
