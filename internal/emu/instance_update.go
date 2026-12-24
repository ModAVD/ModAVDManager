package emu

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/bosskey"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/hostframegen"
	"modavd/internal/hostsuperres"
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
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	if err := m.creationAttempt().RequireReady(i, "不能修改"); err != nil {
		return nil, err
	}
	if in.Engine.Runtime().Process == engine.DarwinNextProcess && m.nextLeasePresent(i) {
		if _, running, err := m.qemuOf(i); err != nil || !running {
			return nil, nextLeaseBusy(i)
		}
	}
	// The switches the configured engine cannot apply are refused
	// here, before any of this request is written (it may carry others too).
	// The engine comes from a strict read: the list shows unreadable metadata
	// as classic, and this request writes.
	entryEngine := in.Engine
	if req.HostSuperResolution != nil && !hostsuperres.Valid(*req.HostSuperResolution) {
		return nil, errs.New(errs.InvalidArgument, "invalid host super resolution: use off, 1080p, 1440p or 2160p")
	}
	if req.HostFrameGenerationMultiplier != nil && !hostframegen.ValidMultiplier(*req.HostFrameGenerationMultiplier) {
		return nil, errs.New(errs.Unsupported, "host frame generation multiplier is outside the supported range")
	}
	// Normalize explicit backend updates into the legacy boolean while rejecting conflicts.
	if req.HostFrameGenerationBackend != nil {
		b := *req.HostFrameGenerationBackend
		if !hostframegen.ValidBackend(b) {
			return nil, errs.New(errs.InvalidArgument, "invalid host frame generation backend: use off, fsr, xess or dlss")
		}
		enabled := b != hostframegen.Off
		if req.HostFrameGeneration != nil && *req.HostFrameGeneration != enabled {
			return nil, errs.New(errs.InvalidArgument, "conflicting host frame generation settings")
		}
		req.HostFrameGeneration = &enabled
	}
	backendAvailable := func(meta *jsonord.Obj) bool {
		backends := m.hostFrameGenerationBackends()
		if req.HostFrameGenerationBackend != nil {
			return hostframegen.Supports(backends, *req.HostFrameGenerationBackend)
		}
		preference := hostframegen.Requested(meta)
		if preference == hostframegen.FSR || preference == hostframegen.XeSS || preference == hostframegen.DLSS {
			return hostframegen.Supports(backends, preference)
		}
		return len(backends) > 0
	}
	diskChange := req.DataPartitionGB != nil || req.DataDiskAuto
	serviceChange := req.AppKeepalive != nil || req.Diagnostics != nil
	var growSpec engine.Spec
	if serviceChange || diskChange || req.SmartMemoryOptimization != nil || req.DeviceProfile != nil || req.ShowWindowFPS != nil || req.NextTranslator != nil || req.HostFrameGeneration != nil || req.HostSuperResolution != nil || req.HostFrameGenerationMultiplier != nil {
		spec, err := strictEngineAt(m, i, "没有修改")
		if err != nil {
			return nil, err
		}
		entryEngine = spec.Kind
		if req.HostSuperResolution != nil && *req.HostSuperResolution != hostsuperres.Off &&
			(spec.Kind != engine.Next || spec.Kind != in.Engine || !slices.Contains(m.hostSuperResolutionTargets(), *req.HostSuperResolution)) {
			return nil, errs.New(errs.Unsupported, "宿主超分辨率需要支持的 Windows 新引擎窗口组件")
		}
		if req.HostFrameGeneration != nil && *req.HostFrameGeneration &&
			(spec.Kind != engine.Next || spec.Kind != in.Engine || !backendAvailable(m.Root.InstanceMeta(i))) {
			return nil, errs.New(errs.Unsupported, "宿主补帧需要支持的 Windows 新引擎窗口组件")
		}
		if req.HostFrameGenerationMultiplier != nil && *req.HostFrameGenerationMultiplier > hostframegen.DefaultMultiplier {
			backend := hostframegen.Resolve(m.Root.InstanceMeta(i), m.hostFrameGenerationBackends())
			if req.HostFrameGenerationBackend != nil {
				backend = *req.HostFrameGenerationBackend
			}
			if req.HostFrameGeneration != nil && !*req.HostFrameGeneration {
				backend = hostframegen.Off
			}
			if spec.Kind != engine.Next || !slices.Contains(m.hostFrameGenerationMultipliers(backend), *req.HostFrameGenerationMultiplier) {
				return nil, errs.New(errs.Unsupported, "requested host frame generation multiplier is not supported by the selected backend and GPU")
			}
		}
		if req.NextTranslator != nil {
			if !windowsTranslator(in) {
				return nil, errs.New(errs.Unsupported, "转译层设置仅适用于 Windows 新引擎的 Google Play 实例")
			}
			if !instsettings.ValidNextTranslator(*req.NextTranslator) {
				return nil, errs.New(errs.InvalidArgument, "转译层只能是 auto、google 或 digitalis")
			}
		}
		if req.ShowWindowFPS != nil && spec.Kind != engine.Next {
			return nil, errs.New(errs.Unsupported, "Android 帧率显示仅适用于新引擎")
		}
		if req.DeviceProfile != nil && (spec.Kind != engine.Next || spec.Kind != in.Engine) {
			return nil, errs.New(errs.Unsupported, "机型预设仅适用于新引擎")
		}
		if req.DeviceProfile != nil && *req.DeviceProfile != avd.DefaultDeviceProfile && !m.deviceProfilesAvailable(in) {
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
	if req.NextTranslator != nil {
		if err := m.setNextTranslator(in, *req.NextTranslator); err != nil {
			return nil, err
		}
	}
	if req.Title != nil || req.MemoryMB != nil || req.CPU != nil || req.FPS != nil || req.Resolution != nil || req.DPI != nil ||
		req.Orientation != nil || req.DataPartitionGB != nil || req.DataDiskAuto || req.Sound != nil || req.DeviceProfile != nil {
		options := avd.UpdateOptions{
			Title: req.Title, MemoryMB: req.MemoryMB, CPU: req.CPU, FPS: req.FPS, Resolution: req.Resolution,
			DPI: req.DPI, Orientation: req.Orientation, DataPartitionGB: req.DataPartitionGB,
			DataDiskAuto: req.DataDiskAuto, Sound: req.Sound, DeviceProfile: req.DeviceProfile,
		}
		if growSpec.Kind == engine.Next {
			applied, err = m.updateNextGrowth(ctx, i, growSpec, options)
		} else {
			applied, err = avd.Update(m.Root, i, options)
		}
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
	nextBoot := len(applied) > 0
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
	// Host presentation is applied on the next window process, never at Android boot.
	if req.HostFrameGeneration != nil || req.HostFrameGenerationMultiplier != nil {
		if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
			previous := hostframegen.Requested(meta)
			if req.HostFrameGeneration != nil {
				if *req.HostFrameGeneration {
					spec, err := strictEngineMeta(i, meta)
					if err != nil {
						return err
					}
					if spec.Kind != engine.Next || spec.Kind != entryEngine || !backendAvailable(meta) {
						return errs.New(errs.Unsupported, "selected host frame generation backend is not supported")
					}
				}
				meta.Set(hostframegen.MetaKey, jsonord.NewBool(*req.HostFrameGeneration))
				if req.HostFrameGenerationBackend != nil {
					meta.Set(hostframegen.BackendMetaKey, jsonord.NewString(*req.HostFrameGenerationBackend))
				}
				if !*req.HostFrameGeneration {
					meta.Set(hostframegen.BackendMetaKey, jsonord.NewString(hostframegen.Off))
				}
			}
			multiplier := hostframegen.RequestedMultiplier(meta)
			backend := hostframegen.Requested(meta)
			if req.HostFrameGenerationMultiplier != nil {
				multiplier = *req.HostFrameGenerationMultiplier
				if multiplier > hostframegen.DefaultMultiplier && !slices.Contains(m.hostFrameGenerationMultipliers(hostframegen.Resolve(meta, m.hostFrameGenerationBackends())), multiplier) {
					return errs.New(errs.Unsupported, "requested host frame generation multiplier is not supported by the selected backend and GPU")
				}
			} else if backend != previous {
				multiplier = hostframegen.DefaultMultiplier
			}
			if req.HostFrameGenerationMultiplier != nil || backend != previous {
				meta.Set(hostframegen.MultiplierMetaKey, jsonord.NewInt(int64(multiplier)))
				applied["host_frame_generation_multiplier"] = multiplier
			}
			return nil
		}); err != nil {
			return nil, err
		}
		if req.HostFrameGeneration != nil {
			applied["host_frame_generation"] = *req.HostFrameGeneration
		}
		if req.HostFrameGenerationBackend != nil {
			applied["host_frame_generation_backend"] = *req.HostFrameGenerationBackend
		}
	}
	// Host spatial reconstruction applies at the next window start, never guest boot.
	if req.HostSuperResolution != nil {
		if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
			if *req.HostSuperResolution != hostsuperres.Off {
				spec, err := strictEngineMeta(i, meta)
				if err != nil {
					return err
				}
				if spec.Kind != engine.Next || spec.Kind != entryEngine || !slices.Contains(m.hostSuperResolutionTargets(), *req.HostSuperResolution) {
					return errs.New(errs.Unsupported, "宿主超分辨率需要支持的 Windows 新引擎窗口组件")
				}
			}
			meta.Set(hostsuperres.MetaKey, jsonord.NewString(*req.HostSuperResolution))
			return nil
		}); err != nil {
			return nil, err
		}
		applied["host_super_resolution"] = *req.HostSuperResolution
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
			meta.Set(smartMemoryKey, jsonord.NewBool(*req.SmartMemoryOptimization))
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
		if req.SmartMemoryOptimization != nil && *req.SmartMemoryOptimization {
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
// and Info. It returns the same metadata snapshot used by the callers; it
// neither probes the guest nor writes settings.
func (m *Manager) instanceConfig(in *avd.Instance) (InstanceConfig, *jsonord.Obj) {
	i := in.Index
	fps, fpsInvalid := in.FPSSetting()
	cfg := InstanceConfig{MemoryMB: avd.MemoryFor(m.Root, i), FPS: fps, FPSInvalid: fpsInvalid, Resolution: in.Resolution()}
	if in.Engine == engine.Next {
		cfg.DeviceProfile = in.DeviceProfile()
	}
	if n, ok := in.CPU(); ok {
		cfg.CPU = n
	}
	if n, ok := in.DataPartitionGB(); ok {
		cfg.DataPartitionGB = n
	}
	if windowsTranslator(in) {
		settings, _ := instsettings.Load(in.Dir, nil)
		cfg.NextTranslator = translatorSetting(settings)
	}
	meta := m.Root.InstanceMeta(i)
	cfg.DPISetting = avd.DPIMeta(meta)
	cfg.Width, cfg.Height, cfg.DPI = in.Display(cfg.DPISetting)
	cfg.Orientation = in.Orientation()
	cfg.DataDiskMode = avd.DataDiskManual
	if avd.DataDiskAutoMeta(meta) && (in.Engine != engine.Next || in.NextPlay()) {
		cfg.DataDiskMode = avd.DataDiskAuto
	}
	cfg.Sound = avd.SoundModeMeta(meta)
	cfg.ShowWindowFPS = in.Engine == engine.Next && windowfps.Enabled(meta)
	cfg.HostFrameGeneration = in.Engine == engine.Next && hostframegen.Enabled(meta)
	cfg.HostFrameGenerationBackends = []string{}
	cfg.HostFrameGenerationMultipliersByBackend = map[string][]int{}
	cfg.HostFrameGenerationBackend = hostframegen.Off
	if in.Engine == engine.Next {
		cfg.HostFrameGenerationBackends, cfg.HostFrameGenerationMultipliersByBackend, cfg.HostFrameGenerationPending = m.hostFrameGenerationOptionsCached()
		cfg.HostFrameGenerationBackend = hostframegen.Resolve(meta, cfg.HostFrameGenerationBackends)
	}
	cfg.HostFrameGenerationAvailable = len(cfg.HostFrameGenerationBackends) > 0
	cfg.HostFrameGenerationMultiplier = hostframegen.RequestedMultiplier(meta)
	cfg.HostFrameGenerationMultipliers = []int{}
	if options := cfg.HostFrameGenerationMultipliersByBackend[cfg.HostFrameGenerationBackend]; len(options) != 0 {
		cfg.HostFrameGenerationMultipliers = options
	}
	cfg.HostSuperResolution = hostsuperres.Off
	cfg.HostSuperResolutionTargets = []string{}
	if in.Engine == engine.Next {
		cfg.HostSuperResolution = hostsuperres.Requested(meta)
		cfg.HostSuperResolutionTargets = m.hostSuperResolutionTargets()
	}
	cfg.HostSuperResolutionAvailable = len(cfg.HostSuperResolutionTargets) > 0
	cfg.SmartMemoryOptimization = smartMemoryEnabled(meta)
	cfg.AppKeepalive = keepBackgroundApps(meta)
	if avd.DataEncryptionMeta(meta) == avd.DataEncryptionNone {
		cfg.DataEncryption = avd.DataEncryptionNone
	}
	if in.NextPlay() {
		cfg.AppKeepalive = nextKeepBackgroundApps(meta)
	}
	return cfg, meta
}

func (m *Manager) hostFrameGenerationAvailable() bool {
	layout := m.Root.WindowProgramLayout()
	return hostframegen.NativeSupported && !layout.Linux && hostframegen.Available(layout.Exe())
}

// WarmHostFrameGenerationArg dispatches the private bounded probe through the
// emulator service, keeping CLI and UI entry points out of process management.
const WarmHostFrameGenerationArg = hostframegen.WarmProbeArg

func RunWarmHostFrameGeneration(args []string) int {
	return hostframegen.RunWarmProbe(args)
}

// WarmHostFrameGeneration refreshes the root-local host GPU capability
// outside HTTP requests. No guest is started and no instance config changes.
func WarmHostFrameGeneration(ctx context.Context, r *root.Root) {
	layout := r.WindowProgramLayout()
	if !hostframegen.NativeSupported || layout.Linux {
		return
	}
	hostframegen.Warm(ctx, layout.Exe())
}
func (m *Manager) hostFrameGenerationOptionsCached() ([]string, map[string][]int, bool) {
	layout := m.Root.WindowProgramLayout()
	if !hostframegen.NativeSupported || layout.Linux {
		return []string{}, map[string][]int{}, false
	}
	return hostframegen.OptionsCached(layout.Exe())
}

func (m *Manager) hostFrameGenerationOptions() ([]string, map[string][]int) {
	layout := m.Root.WindowProgramLayout()
	if !hostframegen.NativeSupported || layout.Linux {
		return []string{}, map[string][]int{}
	}
	return hostframegen.Options(layout.Exe())
}

func (m *Manager) hostFrameGenerationBackends() []string {
	backends, _ := m.hostFrameGenerationOptions()
	return backends
}

func (m *Manager) hostSuperResolutionTargets() []string {
	layout := m.Root.WindowProgramLayout()
	if !hostframegen.NativeSupported || layout.Linux {
		return []string{}
	}
	return hostsuperres.Targets(layout.Exe())
}

func (m *Manager) hostFrameGenerationMultipliers(backend string) []int {
	layout := m.Root.WindowProgramLayout()
	if !hostframegen.NativeSupported || layout.Linux {
		return []int{}
	}
	return hostframegen.Multipliers(layout.Exe(), backend)
}

// These validators describe the configuration contract, without performing a host probe.
func ValidHostFrameGenerationBackend(value string) bool { return hostframegen.ValidBackend(value) }
func ValidHostFrameGenerationMultiplier(value int) bool { return hostframegen.ValidMultiplier(value) }
func ValidHostSuperResolution(value string) bool        { return hostsuperres.Valid(value) }
