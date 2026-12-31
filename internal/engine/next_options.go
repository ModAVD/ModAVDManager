package engine

// What a new-engine instance may be set to, by the process model of its host. A setting is checked, declared
// (EngineCaps) and described (command line help, MCP) from these functions, so a limit changes in one place.

// SupportsCCDAffinity reports whether this process model has a vCPU
// backend. The local L3 topology determines which choices can be offered.
func SupportsCCDAffinity(p ProcessModel) bool {
	return p == WindowsNextProcess || p == LinuxNextProcess
}

// CPURange is the number of guest cores, both ends included. Choices are suggestions within it.
type CPURange struct {
	Min, Max int
	Choices  []int
}

// NextCPURange: the x86 emulator clamps SMP at six cores, on every host so far.
func NextCPURange(ProcessModel) CPURange {
	return CPURange{Min: 1, Max: 6, Choices: []int{1, 2, 4, 6}}
}

// The values of next_render_mode in modavd.toml, besides auto.
const (
	RenderHardware = "hardware"
	RenderSoftware = "software"
)

// RenderModes are the ways to draw that the host's new engine starts with.
func RenderModes(p ProcessModel) []string {
	switch p {
	case WindowsNextProcess, LinuxNextProcess:
		return []string{RenderHardware, RenderSoftware}
	case DarwinNextProcess:
		return []string{RenderHardware}
	}
	return nil
}

// The values of next_graphics_backend in modavd.toml, besides auto: the guest's OpenGL ES driver. A native Vulkan app
// is the same with both.
const (
	GraphicsVulkan = "vulkan" // ANGLE over Vulkan, the engine's default
	GraphicsOpenGL = "opengl" // the emulator's translator to the host's OpenGL
)

// GraphicsBackends are the drivers that can be chosen, nil where there is no choice.
func GraphicsBackends(p ProcessModel) []string {
	if p == LinuxNextProcess {
		return []string{GraphicsVulkan, GraphicsOpenGL}
	}
	return nil
}
