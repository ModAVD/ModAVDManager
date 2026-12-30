package avd

import (
	"strings"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
)

// graphicsBackendKey is the config.ini key of the Linux packages 0.61.x. The choice is next_graphics_backend in
// modavd.toml now; the key counts while the file says nothing and goes away with the next change.
const graphicsBackendKey = "modavd.graphicsBackend"

// OpenGLBootArg tells the modavd_gles module that this boot is for the emulator's OpenGL ES translator.
const OpenGLBootArg = "modavd.graphics=opengl"

// GPUMode is the render setting the instance starts with, in the words of hw.gpu.mode ("host", "software"). On the new
// engine next_render_mode in modavd.toml goes before config.ini, which may hold anything.
func (in *Instance) GPUMode(s instsettings.Settings) string {
	if in.Engine == engine.Next {
		switch s.NextRenderMode {
		case engine.RenderHardware:
			return "host"
		case engine.RenderSoftware:
			return "software"
		}
	}
	return in.Config.Value("hw.gpu.mode")
}

// GraphicsBackend is the guest's OpenGL ES driver from the next cold boot, "" for an instance that has no choice.
func (in *Instance) GraphicsBackend(s instsettings.Settings) string {
	return in.graphicsBackend(in.Engine.Runtime().Process, s)
}

func (in *Instance) graphicsBackend(p engine.ProcessModel, s instsettings.Settings) string {
	if choice := in.graphicsChoice(p, s); choice != "" {
		return choice
	}
	if in.hasGraphicsBackends(p, s) {
		return engine.GraphicsVulkan
	}
	return ""
}

// GraphicsChoice is GraphicsBackend where it was chosen, "" where the engine's default is left alone.
func (in *Instance) GraphicsChoice(s instsettings.Settings) string {
	return in.graphicsChoice(in.Engine.Runtime().Process, s)
}

func (in *Instance) graphicsChoice(p engine.ProcessModel, s instsettings.Settings) string {
	if !in.hasGraphicsBackends(p, s) {
		return ""
	}
	if s.Source(instsettings.KeyNextGraphics) == instsettings.File {
		return s.NextGraphicsBackend
	}
	switch old := in.Config.Value(graphicsBackendKey); old {
	case engine.GraphicsVulkan, engine.GraphicsOpenGL:
		return old
	}
	return ""
}

// BootGraphics is GraphicsChoice as a boot applies it: without KernelSU a chosen OpenGL is left out, and the boot uses
// the engine's default.
func (in *Instance) BootGraphics(s instsettings.Settings) string {
	return in.bootGraphics(in.Engine.Runtime().Process, s)
}

func (in *Instance) bootGraphics(p engine.ProcessModel, s instsettings.Settings) string {
	choice := in.graphicsChoice(p, s)
	if choice == engine.GraphicsOpenGL && (s.Unreadable() || s.Invalid(instsettings.KeyNextKernelSU) || s.NextKernelSU != "on") {
		return ""
	}
	return choice
}

// hasGraphicsBackends: OpenGL needs the module loader of the Play image and the host's graphics card.
func (in *Instance) hasGraphicsBackends(p engine.ProcessModel, s instsettings.Settings) bool {
	return in.Engine == engine.Next && engine.GraphicsBackends(p) != nil && in.NextPlay() &&
		strings.EqualFold(strings.TrimSpace(in.GPUMode(s)), "host")
}

// ValidateGraphicsBackend checks a new choice for this instance.
func (in *Instance) ValidateGraphicsBackend(s instsettings.Settings, value string) error {
	if in.GraphicsBackend(s) == "" {
		return errs.New(errs.Unsupported, "图形后端仅适用于使用硬件渲染的 Linux 新引擎 Google Play 实例")
	}
	if value != engine.GraphicsVulkan && value != engine.GraphicsOpenGL {
		return errs.New(errs.InvalidArgument, "图形后端只能是 vulkan 或 opengl")
	}
	return nil
}
