package guesttune

import (
	"context"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"strings"
)

// readRenderer prints what SurfaceFlinger draws with. Up to Android 16 that is a line "GLES: vendor, renderer, version".
// Android 17 composes with Vulkan and names the device in the block "RE Vulkan" instead.
const readRenderer = `dumpsys SurfaceFlinger | sed -n -e '/GLES:/p' -e '/RE Vulkan/,/^]/{/^ *Name:/p;}'`

// RendererState reads the guest's renderer and says whether it is a software implementation, and whether the
// read gave a renderer at all. Without a usable GPU driver the guest falls back to software (SwiftShader on the
// classic engine, lavapipe on the new one): the picture is right, but the title screen alone takes 6.6 cores. Record
// it and say so instead of putting up with it silently. mode is the render setting this boot runs with
// (avd.Instance.GPUMode, "" where none is recorded): a boot that chose software itself is not told to update its driver.
func (m Service) RendererState(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, mode string) (renderer string, software, ok bool) {
	if avd.DeviceNamesSupported(inst.Engine.Runtime().Process) {
		names := inst.BootDeviceNames(settings)
		if names.GLVendor != nil || names.GLRenderer != nil {
			return "", false, false
		}
	}
	i := inst.Index
	res := m.Shell(ctx, i, readRenderer, 0)
	if res.Code == 0 {
		renderer = parseRenderer(res.Out)
	}
	software = isSoftwareRenderer(renderer)
	ok = res.Code == 0 && renderer != ""
	if software {
		if SoftwareSetting(mode) {
			m.Log.Warnf("ModAVD 实例 %d 正在用软件渲染（%s）：渲染设置就是 software，游戏会占满 CPU", i, renderer)
		} else {
			m.Log.Warnf("ModAVD 实例 %d 正在用软件渲染（%s）：没有可用的显卡驱动，游戏会占满 CPU，请更新显卡驱动", i, renderer)
		}
	}
	return renderer, software, ok
}

// isSoftwareRenderer: the renderer string names a software implementation: SwiftShader (the classic engine's
// fallback) or lavapipe / llvmpipe (the new engine's software Vulkan device, libvulkan_lvp.dll; the same
// "device type 4 = CPU" judgement vkprobe.go makes of a probe). Any other string is a hardware driver's own.
func isSoftwareRenderer(renderer string) bool {
	s := strings.ToLower(renderer)
	return strings.Contains(s, "swiftshader") || strings.Contains(s, "llvmpipe") || strings.Contains(s, "lavapipe")
}

// SoftwareSetting: the render setting is software (avd.Instance.GPUMode; ModAVD/ModAVD#442 opened it for the new
// engine, which renders with lavapipe then).
func SoftwareSetting(mode string) bool {
	return strings.EqualFold(strings.TrimSpace(mode), "software")
}

// parseRenderer picks the renderer from the output of readRenderer. The Vulkan device of the guest is called
// "Virtio-GPU GFXStream (<the GPU of the computer>)".
func parseRenderer(out string) string {
	for _, line := range contract.OutputLines(out) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "GLES:") {
			return line
		}
		if name, ok := strings.CutPrefix(line, "Name:"); ok && strings.TrimSpace(name) != "" {
			return "Vulkan: " + strings.TrimSpace(name)
		}
	}
	return ""
}

// RecheckRenderer re-reads the renderer when this boot runs with a render setting the record was not made with
// (ModAVD/ModAVD#612): the first boot detects the renderer once, so an instance whose render setting changed
// since would keep showing the old one. The graphics backend (avd.Instance.BootGraphics) is part of the setting. Only a boot this call launched (setupLaunched): an adopted or owed qemu may
// predate the setting's change, and the renderer it shows belongs to the setting it was launched with. A record
// without a render setting (an instance initialized before it was recorded, or a first boot whose read failed) is
// read again too. The record is left alone when the read gives no renderer: the next boot tries again.
func (m Service) RecheckRenderer(ctx context.Context, inst *avd.Instance, settings instsettings.Settings) {
	i := inst.Index
	meta := m.Root.InstanceMeta(i)
	if meta == nil {
		return
	}
	mode, graphics := inst.GPUMode(settings), inst.BootGraphics(settings)
	recordedGraphics := meta.Get("graphicsBackend")
	if v := meta.Get("gpuMode"); v != nil {
		recorded, _ := v.Str()
		// Without a record nothing was chosen: that is every instance from before the record.
		if backend, _ := recordedGraphics.Str(); sameRenderSetting(recorded, mode) && backend == graphics {
			return
		}
	}
	renderer, software, ok := m.RendererState(ctx, inst, settings, mode)
	if !ok {
		return
	}
	changes := map[string]*jsonord.Value{
		"renderer":         jsonord.NewString(renderer),
		"softwareRenderer": jsonord.NewBool(software),
		"gpuMode":          jsonord.NewString(mode),
	}
	if graphics != "" || recordedGraphics != nil {
		changes["graphicsBackend"] = jsonord.NewString(graphics)
	}
	if err := m.Root.UpdateInstanceMeta(i, changes); err != nil {
		m.Log.Warnf("实例 %d 渲染设置变了，重新检测的渲染器没写进 mas-avd.json: %v", i, err)
		return
	}
	if graphics != "" {
		mode += " + " + graphics
	}
	m.Log.Infof("实例 %d 渲染设置已改为 %s，渲染器重新检测为：%s", i, mode, renderer)
}

// sameRenderSetting: two render settings are the same render setting (surrounding space and case do not matter).
func sameRenderSetting(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// RendererRecordStale: the renderer record was made with another render setting than the instance has now, so it is a
// last result, not this boot's (ModAVD/ModAVD#612). The setting is the render mode and the graphics backend, "" where
// none was chosen or recorded. Only the new engine reads hw.gpu.mode: for the classic engine the
// setting says nothing about the detection, so its record is never stale. A record without a renderer is not stale
// either: there is nothing to misattribute (the next launched boot reads it again).
func RendererRecordStale(k engine.Kind, renderer string, software bool, recordedMode, mode, recordedGraphics, graphics string) bool {
	if k != engine.Next || (renderer == "" && !software) {
		return false
	}
	return !sameRenderSetting(recordedMode, mode) || recordedGraphics != graphics
}
