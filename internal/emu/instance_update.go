package emu

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/bosskey"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/hostsched"
	emuinstallerx "modavd/internal/emu/installerx"
	"modavd/internal/emu/ksu"
	"modavd/internal/emu/precheck"
	emuwatch "modavd/internal/emu/watch"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/windowfps"
)

// Update changes title / memory / cpu / fps / data partition size / sound (next boot), the data partition's automatic
// growth and diagnostics (at once).
func (m *Manager) Update(ctx context.Context, i int, req UpdateRequest) (*UpdateResult, error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	if _, err := avd.ValidateDisplay(req.Resolution, req.Size); err != nil {
		return nil, err
	}
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	if err := m.creationAttempt().RequireReady(i, "不能修改"); err != nil {
		return nil, err
	}
	if in.Engine.Runtime().Process == engine.DarwinNextProcess && m.nextLeasePresent(i) {
		if _, running, err := m.qemuOf(i); err != nil || !running {
			return nil, emuboot.NextLeaseBusy(i)
		}
	}
	// The switches the configured engine cannot apply are refused
	// here, before any of this request is written (it may carry others too).
	// The engine comes from a strict read: the list shows unreadable metadata
	// as classic, and this request writes.
	entryEngine := in.Engine
	diskChange := req.DataPartitionGB != nil || req.DataDiskAuto
	serviceChange := req.AppKeepalive != nil || req.Diagnostics != nil
	var growSpec engine.Spec
	if req.CCDAffinity != nil || serviceChange || diskChange || req.SmartMemoryOptimization != nil || req.DeviceNames.Changed() || req.GraphicsBackend != nil || req.DeviceProfile != nil || req.ShowWindowFPS != nil || req.FrameGeneration.Any() || req.NextTranslator != nil || req.NextInstaller != nil {
		spec, err := strictEngineAt(m, i, "没有修改")
		if err != nil {
			return nil, err
		}
		entryEngine = spec.Kind
		if req.CCDAffinity != nil {
			if spec.Kind != in.Engine || !engine.SupportsCCDAffinity(spec.Process) {
				return nil, errs.New(errs.Unsupported, "单 CCD 绑核仅适用于 Windows 和 Linux 新引擎")
			}
			if !hostsched.CCDSupported(*req.CCDAffinity, hostsched.CCDOptions()) {
				return nil, errs.New(errs.InvalidArgument, "单 CCD 选项不可用，请选择默认调度或本机可用的组")
			}
		}
		if req.NextTranslator != nil {
			if spec.Kind != in.Engine || !ksu.SupportsTranslatorSetting(in) {
				return nil, errs.New(errs.Unsupported, "转译层设置仅适用于 Windows 和 Linux 新引擎的 Google Play 实例")
			}
			if !instsettings.ValidNextTranslator(*req.NextTranslator) {
				return nil, errs.New(errs.InvalidArgument, "转译层只能是 auto、google 或 digitalis")
			}
		}
		if req.NextInstaller != nil {
			if spec.Kind != in.Engine || !emuinstallerx.SupportsNext(in) {
				return nil, errs.New(errs.Unsupported, "应用安装器设置仅适用于 Windows 新引擎的 Google Play 实例")
			}
			if !instsettings.ValidNextInstaller(*req.NextInstaller) {
				return nil, errs.New(errs.InvalidArgument, "应用安装器只能是 auto、installerx 或 stock")
			}
		}
		if req.ShowWindowFPS != nil && spec.Kind != engine.Next {
			return nil, errs.New(errs.Unsupported, "Android 帧率显示仅适用于新引擎")
		}
		if req.ShowWindowFPS != nil && !windowFPSSupported(spec.Runtime) {
			return nil, errs.New(errs.Unsupported, "macOS 上的窗口不支持显示 Android 帧率")
		}
		if req.FrameGeneration.Any() {
			if !root.CurrentPlatform().Capabilities().FrameGeneration || spec.Kind != engine.Next {
				return nil, errs.New(errs.Unsupported, "补帧和超分辨率仅适用于 Windows 新引擎")
			}
			if err := req.FrameGeneration.Validate(); err != nil {
				return nil, err
			}
		}
		if req.DeviceNames.Changed() {
			if spec.Kind != engine.Next || spec.Kind != in.Engine || !avd.DeviceNamesSupported(spec.Process) {
				return nil, errs.New(errs.Unsupported, "CPU 和 GPU 名称设置仅适用于 Windows 和 Linux 新引擎")
			}
			if err := req.DeviceNames.Validate(); err != nil {
				return nil, err
			}
		}
		if req.GraphicsBackend != nil {
			settings, _ := instsettings.Load(in.Dir, nil)
			if err := in.ValidateGraphicsBackend(settings, *req.GraphicsBackend); err != nil {
				return nil, err
			}
			if *req.GraphicsBackend == engine.GraphicsOpenGL && !m.ksuService().OpenGLAvailable(in, settings) {
				return nil, errs.New(errs.Unsupported, "OpenGL 图形后端需要 KernelSU").
					WithAdvice("请确认 KernelSU 组件完整，并且实例的 modavd.toml 没有把 next_kernelsu 设为 off")
			}
		}
		if req.DeviceProfile != nil && (spec.Kind != engine.Next || spec.Kind != in.Engine) {
			return nil, errs.New(errs.Unsupported, "机型预设仅适用于新引擎")
		}
		if req.DeviceProfile != nil && *req.DeviceProfile != avd.DefaultDeviceProfile && !avd.DeviceNamesSupported(spec.Process) {
			return nil, errs.New(errs.Unsupported, "机型预设仅适用于 Windows 和 Linux 新引擎")
		}
		if (req.DeviceNames.HasValues() || (req.DeviceProfile != nil && *req.DeviceProfile != avd.DefaultDeviceProfile)) && !m.deviceProfilesAvailable(in) {
			return nil, errs.New(errs.Unsupported, "机型预设需要 Google Play 镜像和 KernelSU")
		}
		if req.SmartMemoryOptimization != nil && *req.SmartMemoryOptimization && (spec.Kind != engine.Next || !smartMemorySupported(in)) {
			return nil, errs.New(errs.Unsupported, "智能优化内存需要 Windows 新引擎、Google Play 镜像和 KernelSU")
		}
		if serviceChange {
			if err := requireNextServices(in, (req.AppKeepalive != nil && !*req.AppKeepalive) || (req.Diagnostics != nil && *req.Diagnostics)); err != nil {
				return nil, err
			}
		}
		if diskChange && spec.Kind == engine.Next {
			growSpec = spec
			settings, _ := instsettings.Load(in.Dir, os.Getenv)
			if settings.NextKernelSU == "off" {
				return nil, errs.New(errs.Unsupported, "新引擎关闭了 KernelSU，不能扩展数据盘的文件系统").
					WithAdvice("先把实例目录中 modavd.toml 的 guest.next_kernelsu 改为 on，再设置数据盘大小")
			}
		}
		if req.AppKeepalive != nil {
			if err := requireEngineFeature(spec, spec.Features.AppKeepalive, "应用保活"); err != nil {
				return nil, err
			}
		}
		if req.Diagnostics != nil {
			if err := requireEngineFeature(spec, spec.Features.Diagnostics, "诊断模式"); err != nil {
				return nil, err
			}
		}
	}
	language, zone, localeRequest, err := m.regionalChoices(req.Language, req.TimeZone)
	if err != nil {
		return nil, err
	}
	// Diagnostics is an immediate logging policy, not an AVD hardware edit. Do not validate or rewrite unrelated
	// legacy disk sizes or AUTO-MAS's automatic memory when the request only changes this switch.
	applied := map[string]any{}
	// checked before anything is written, so a bad key leaves the other settings of the same request unwritten too
	var bossKey string
	if req.BossKey != nil {
		if err := requireWindows(); err != nil {
			return nil, errs.Wrap(errs.Unsupported, err, "老板键只在 Windows 上有")
		}
		if bossKey, err = bosskey.Normalize(*req.BossKey); err != nil {
			return nil, err
		}
	}
	// First of the writes: a modavd.toml that cannot be edited leaves the rest of the request unwritten too.
	if req.HostGPU != nil {
		if err := requireWindows(); err != nil {
			return nil, errs.Wrap(errs.Unsupported, err, "按实例选择显卡仅支持 Windows")
		}
		if !instsettings.ValidHostGPU(*req.HostGPU) {
			return nil, errs.New(errs.InvalidArgument, "显卡选择格式不正确，请重新选择").WithAdvice("选择「自动」或列表中的显卡")
		}
		if *req.HostGPU != instsettings.AutoValue {
			devices, err := precheck.HostGPUDevices(ctx)
			if err != nil {
				return nil, errs.New(errs.NotReady, "无法确认所选显卡当前是否可用，请重试").WithAdvice("也可以先选择「自动」").WithOutput(err.Error())
			}
			found := false
			for _, d := range devices {
				if d.Key == *req.HostGPU {
					found = true
					break
				}
			}
			if !found {
				return nil, errs.New(errs.InvalidArgument, "所选显卡当前不可用，请重新选择").WithAdvice("选择「自动」或列表中的显卡")
			}
		}
	}
	if req.NextTranslator != nil {
		if err := m.setNextTranslator(in, *req.NextTranslator); err != nil {
			return nil, err
		}
	}
	if req.NextInstaller != nil {
		if err := m.setNextInstaller(in, *req.NextInstaller); err != nil {
			return nil, err
		}
	}
	if req.HostGPU != nil {
		if err := m.setHostGPU(in, *req.HostGPU); err != nil {
			return nil, err
		}
	}
	var ccdRestart bool
	if req.Title != nil || req.MemoryMB != nil || req.CPU != nil || req.FPS != nil || req.Resolution != nil || req.Size != nil || req.DPI != nil ||
		req.Orientation != nil || req.DataPartitionGB != nil || req.DataDiskAuto || req.Sound != nil || req.DeviceNames.Changed() || req.GraphicsBackend != nil || req.DeviceProfile != nil {
		options := avd.UpdateOptions{
			CCDAffinity: req.CCDAffinity,
			Title:       req.Title, MemoryMB: req.MemoryMB, CPU: req.CPU, FPS: req.FPS, Resolution: req.Resolution, Size: req.Size,
			DPI: req.DPI, Orientation: req.Orientation, DataPartitionGB: req.DataPartitionGB,
			DataDiskAuto: req.DataDiskAuto, Sound: req.Sound, DeviceProfile: req.DeviceProfile, DeviceNames: req.DeviceNames, GraphicsBackend: req.GraphicsBackend,
		}
		_, sizeSetting := avd.ResolutionSetting(in.Dir, req.Resolution, req.Size)
		switch {
		case growSpec.Kind == engine.Next: // takes the start lock too
			applied, err = m.updateNextGrowth(ctx, i, growSpec, options)
		case req.CCDAffinity != nil || req.DeviceNames.Changed() || req.GraphicsBackend != nil || sizeSetting:
			applied, err = m.updateWithStartLock(i, options)
		default:
			applied, err = avd.Update(m.Root, i, options)
		}
		if err != nil {
			return nil, err
		}
	} else if req.CCDAffinity != nil {
		// A policy-only edit must not rewrite config.ini or validate unrelated legacy hardware.
		ccdRestart, err = m.setCCDAffinity(in, *req.CCDAffinity)
		if err != nil {
			return nil, err
		}
	}
	if applied == nil {
		applied = map[string]any{}
	}
	if req.NextTranslator != nil {
		applied["next_translator"] = *req.NextTranslator
	}
	if req.NextInstaller != nil {
		applied["next_installer"] = *req.NextInstaller
	}
	if req.HostGPU != nil {
		applied["host_gpu"] = *req.HostGPU
	}
	if language != nil || zone != nil {
		if err := m.saveRegional(i, language, zone, localeRequest); err != nil {
			return nil, err
		}
		if language != nil {
			applied["language"] = *language
		}
		if zone != nil {
			applied["time_zone"] = *zone
		}
	}
	if req.AppKeepalive != nil {
		err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
			// The write judges the engine in the metadata it holds, not the
			// entry's earlier read.
			spec, err := strictEngineMeta(i, meta)
			if err != nil {
				return err
			}
			if err := requireEngineFeature(spec, spec.Features.AppKeepalive, "应用保活"); err != nil {
				return err
			}
			if spec.Kind != entryEngine || spec.Kind != in.Engine {
				return errs.New(errs.NotReady, "实例引擎已变更，请重试")
			}
			meta.Set(appKeepaliveKey, jsonord.NewBool(*req.AppKeepalive))
			return nil
		})
		if err != nil {
			return nil, err
		}
		applied["app_keepalive"] = *req.AppKeepalive
	}
	nextBoot := len(applied) > 0 || ccdRestart
	if req.CCDAffinity != nil {
		applied["ccd_affinity"] = *req.CCDAffinity
	}
	// Read when the window program starts, not at boot: not a next-boot change.
	if req.ShowWindowFPS != nil {
		if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
			spec, err := strictEngineMeta(i, meta)
			if err != nil {
				return err
			}
			if spec.Kind != engine.Next {
				return errs.New(errs.NotReady, "实例引擎已变更，请重试")
			}
			meta.Set(windowfps.MetaKey, jsonord.NewBool(*req.ShowWindowFPS))
			return nil
		}); err != nil {
			return nil, err
		}
		applied["show_window_fps"] = *req.ShowWindowFPS
	}
	if c := req.FrameGeneration; c.Any() {
		if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
			spec, err := strictEngineMeta(i, meta)
			if err != nil {
				return err
			}
			if spec.Kind != engine.Next {
				return errs.New(errs.NotReady, "实例引擎已变更，请重试")
			}
			c.Write(meta)
			return nil
		}); err != nil {
			return nil, err
		}
		if c.Backend != nil {
			applied["frame_generation"] = *c.Backend
		}
		if c.Multiplier != nil {
			applied["frame_multiplier"] = *c.Multiplier
		}
		if c.Upscale != nil {
			applied["super_resolution"] = *c.Upscale
		}
	}
	if req.SmartMemoryOptimization != nil {
		err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
			if *req.SmartMemoryOptimization {
				spec, err := strictEngineMeta(i, meta)
				if err != nil {
					return err
				}
				if spec.Kind != engine.Next {
					return errs.New(errs.NotReady, "实例引擎已变更，请重试")
				}
			}
			meta.Set(emuwatch.SmartMemoryKey, jsonord.NewBool(*req.SmartMemoryOptimization))
			return nil
		})
		if err != nil {
			return nil, err
		}
		applied["smart_memory_optimization"] = *req.SmartMemoryOptimization
	}
	var cleanup *DiagnosticsCleanup
	var warnings []string
	if req.FPS != nil {
		// ModAVD/ModAVD#286: taken to a step, not refused (avd.ValidateFPS); said with the result
		if v, ok := applied["fps"].(int); ok && v != *req.FPS {
			warnings = append(warnings, avd.FPSAdjusted(*req.FPS, v))
		}
	}
	if req.Diagnostics != nil {
		col := &logx.Collector{}
		cleanup, err = m.withLog(col.Sink()).SetDiagnostics(ctx, i, *req.Diagnostics)
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, col.Messages()...)
		applied["diagnostics"] = *req.Diagnostics
	}
	if req.BossKey != nil {
		if err := m.setBossKey(i, bossKey); err != nil {
			return nil, err
		}
		applied["boss_key"] = bossKey
	}
	m.Log.Infof("已写入 ModAVD 实例 %d 的设置: %s", i, formatApplied(applied))
	in, err = m.instance(i)
	if err != nil {
		return nil, err
	}
	var p *host.Process
	q, ok, err := m.qemuOf(i)
	if err != nil {
		return nil, err
	}
	if ok {
		p = &q
		if req.CCDAffinity != nil && !ccdRestart || (req.SmartMemoryOptimization != nil && *req.SmartMemoryOptimization) {
			m.startBootWatch(i, q, engine.Next)
		}
		if nextBoot {
			m.Log.Infof("ModAVD 实例 %d 正在运行，设置改动下次开机生效", i)
		}
	}
	return &UpdateResult{Instance: m.instanceInfo(ctx, in, p, nil), Applied: applied, AppliesNextBoot: p != nil && nextBoot,
		DiagnosticsCleanup: cleanup, Warnings: warnings}, nil
}

// formatApplied is "cpu=4, memory_mb=4096" (sorted, so the log line is stable).
func formatApplied(applied map[string]any) string {
	if len(applied) == 0 {
		return "无改动"
	}
	keys := make([]string, 0, len(applied))
	for k := range applied {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for n, k := range keys {
		parts[n] = fmt.Sprintf("%s=%v", k, applied[k])
	}
	return strings.Join(parts, ", ")
}

// instanceConfig projects the persisted hardware and policy settings for List
// and Info from the same instance record as the rest of the row.
func instanceConfig(in *avd.Instance, meta *jsonord.Obj, settings instsettings.Settings) InstanceConfig {
	fps, fpsInvalid := in.FPSSetting()
	cfg := InstanceConfig{MemoryMB: avd.MemoryForMeta(meta), FPS: fps, FPSInvalid: fpsInvalid, Resolution: in.Resolution()}
	if in.Engine == engine.Next {
		cfg.DeviceProfile = in.DeviceProfile()
		if avd.DeviceNamesSupported(in.Engine.Runtime().Process) {
			cfg.DeviceNames = in.DeviceNames(settings)
		}
	}
	if n, ok := in.CPU(); ok {
		cfg.CPU = n
	}
	if n, ok := in.DataPartitionGB(); ok {
		cfg.DataPartitionGB = n
	}
	cfg.GraphicsBackend = in.GraphicsBackend(settings)
	if ksu.SupportsTranslatorSetting(in) {
		cfg.NextTranslator = ksu.TranslatorSetting(settings)
	}
	if emuinstallerx.SupportsNext(in) {
		cfg.NextInstaller = emuinstallerx.NextSetting(settings)
	}
	// Missing/auto is intentionally omitted, like the other optional settings.
	cfg.HostGPU = settings.HostGPU
	cfg.DPISetting = avd.DPIMeta(meta)
	cfg.Width, cfg.Height, cfg.DPI = in.Display(cfg.DPISetting)
	cfg.Orientation = in.Orientation()
	cfg.DataDiskMode = avd.DataDiskManual
	if avd.DataDiskAutoMeta(meta) && (in.Engine != engine.Next || in.NextPlay()) {
		cfg.DataDiskMode = avd.DataDiskAuto
	}
	cfg.Sound = avd.SoundModeMeta(meta)
	cfg.ShowWindowFPS = in.Engine == engine.Next && windowfps.Enabled(meta)
	if engine.SupportsCCDAffinity(in.Engine.Runtime().Process) {
		groups := hostsched.CCDOptions()
		if len(groups) > 1 || settings.CCDAffinity != "" && settings.CCDAffinity != instsettings.AutoValue {
			cfg.CCDAffinity = settings.CCDAffinity
			cfg.CCDGroups = &groups
		}
	}
	if in.Engine.Runtime().Process == engine.WindowsNextProcess {
		s := framegen.FromMeta(meta)
		cfg.FrameGeneration, cfg.FrameMultiplier, cfg.SuperResolution = s.Backend, s.Multiplier, s.Upscale
	}
	cfg.SmartMemoryOptimization = emuwatch.SmartMemoryEnabled(meta)
	cfg.AppKeepalive = keepBackgroundApps(meta)
	if avd.DataEncryptionMeta(meta) == avd.DataEncryptionNone {
		cfg.DataEncryption = avd.DataEncryptionNone
	}
	if in.NextPlay() {
		cfg.AppKeepalive = nextKeepBackgroundApps(meta)
	}
	return cfg
}

// updateWithStartLock is avd.Update for a change that also goes to modavd.toml.
func (m *Manager) updateWithStartLock(i int, options avd.UpdateOptions) (map[string]any, error) {
	lock, err := m.watchStartLock(i)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()
	return avd.Update(m.Root, i, options)
}

func (m *Manager) setCCDAffinity(in *avd.Instance, value string) (bool, error) {
	lock, err := m.watchStartLock(in.Index)
	if err != nil {
		return false, err
	}
	defer lock.Unlock()
	spec, err := strictEngineAt(m, in.Index, "没有修改")
	if err != nil {
		return false, err
	}
	if spec.Kind != in.Engine || !engine.SupportsCCDAffinity(spec.Process) {
		return false, errs.New(errs.NotReady, "实例引擎已变更，请重试")
	}
	s, _ := instsettings.Load(in.Dir, nil)
	// Never widen a running process mask. The legacy scheduling decision
	// (including any X3D pin) is made at boot, outside the thread watcher.
	restart := s.CCDAffinity != value && (s.CCDAffinity == instsettings.AutoValue || value == instsettings.AutoValue)
	return restart, instsettings.Save(in.Dir, in.Engine, [][2]string{{instsettings.KeyCCDAffinity, value}})
}

func (m *Manager) setNextTranslator(in *avd.Instance, value string) error {
	lock, err := m.watchStartLock(in.Index)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	return m.ksuService().SetNextTranslator(in, value)
}

func (m *Manager) setNextInstaller(in *avd.Instance, value string) error {
	lock, err := m.watchStartLock(in.Index)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	return m.installerXService().SetNext(in, value)
}

type DeviceOptions struct {
	HardwarePresets  map[string]avd.DeviceNames `json:"hardware_presets,omitempty"`
	DeviceProfiles   []avd.DeviceProfile        `json:"device_profiles"`
	ProfileAvailable bool                       `json:"profile_available"`
	// OpenGLAvailable: graphics_backend can be set to opengl now
	OpenGLAvailable bool `json:"opengl_available,omitempty"`
}

func (m *Manager) DeviceOptions(_ context.Context, i int) (*DeviceOptions, error) {
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	if in.Engine != engine.Next {
		return nil, errs.New(errs.Unsupported, "机型预设仅适用于新引擎")
	}
	opts := &DeviceOptions{DeviceProfiles: avd.DeviceProfiles(), ProfileAvailable: m.deviceProfilesAvailable(in)}
	if avd.DeviceNamesSupported(in.Engine.Runtime().Process) {
		opts.HardwarePresets = avd.DeviceNamePresets()
	}
	settings, _ := instsettings.Load(in.Dir, nil)
	opts.OpenGLAvailable = m.ksuService().OpenGLAvailable(in, settings)
	return opts, nil
}

func (m *Manager) deviceProfilesAvailable(in *avd.Instance) bool {
	if in.Engine.Runtime().Setup != engine.SetupStock {
		return nextServicesAvailable(in)
	}
	settings, _ := instsettings.Load(in.Dir, os.Getenv)
	return m.ksuService().StockProfilesAvailable(in, settings)
}
