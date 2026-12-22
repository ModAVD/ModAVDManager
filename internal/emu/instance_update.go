package emu

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/bosskey"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/hostframegen"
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
	// The switches the configured engine cannot apply are refused
	// here, before any of this request is written (it may carry others too).
	// The engine comes from a strict read: the list shows unreadable metadata
	// as classic, and this request writes.
	entryEngine := in.Engine
	diskChange := req.DataPartitionGB != nil || req.DataDiskAuto
	serviceChange := req.AppKeepalive != nil || req.Diagnostics != nil
	var growSpec engine.Spec
	if serviceChange || diskChange || req.SmartMemoryOptimization != nil || req.DeviceProfile != nil || req.ShowWindowFPS != nil || req.HostFrameGeneration != nil {
		spec, err := strictEngineAt(m, i, "没有修改")
		if err != nil {
			return nil, err
		}
		entryEngine = spec.Kind
		if req.HostFrameGeneration != nil && *req.HostFrameGeneration &&
			(spec.Kind != engine.Next || spec.Kind != in.Engine || !m.hostFrameGenerationAvailable()) {
			return nil, errs.New(errs.Unsupported, "宿主补帧需要支持的 Windows 新引擎窗口组件")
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
	if req.HostFrameGeneration != nil {
		if err := m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
			if *req.HostFrameGeneration {
				spec, err := strictEngineMeta(i, meta)
				if err != nil {
					return err
				}
				if spec.Kind != engine.Next || spec.Kind != entryEngine || !m.hostFrameGenerationAvailable() {
					return errs.New(errs.Unsupported, "宿主补帧需要支持的 Windows 新引擎窗口组件")
				}
			}
			meta.Set(hostframegen.MetaKey, jsonord.NewBool(*req.HostFrameGeneration))
			return nil
		}); err != nil {
			return nil, err
		}
		applied["host_frame_generation"] = *req.HostFrameGeneration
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
	cfg.HostFrameGenerationAvailable = in.Engine == engine.Next && m.hostFrameGenerationAvailable()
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
	return root.CurrentPlatform().Windows() && !layout.Linux && hostframegen.Available(layout.Exe())
}
