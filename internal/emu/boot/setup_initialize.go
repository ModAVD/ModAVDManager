package boot

import (
	"context"
	"fmt"
	"sync"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/diag"
	"modavd/internal/emu/guesthome"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// The caller binds these side effects to the same current guest. This package
// sequences the work and the metadata commit, never granting guest privileges.
type ClassicInitialization struct {
	Basic                         func() adb.Result
	DisablePreinstalled, Launcher func() string
	Renderer                      func(string) (name string, software, observed bool)
}

type NextInput struct {
	Rooted, Launched, LinkerUnknown bool
	LogPath                         string
	// Non-nil if creation already attempted to disable Bluetooth.
	BluetoothResult *adb.Result
}

type NextInitialization struct {
	ClassicInitialization
	Check                       func() error
	LauncherAvailable           func() bool
	GPUConfig                   func() string
	Orientation, Zone, Language func() error
	RecordPreinstalled          func()
}

func Initialized(r *root.Root, i int) bool {
	meta := r.InstanceMeta(i)
	return meta != nil && contract.JSONTruthy(meta.Get("initialized"))
}

// InitializeSDK is the persistent setup after the first boot (AUTO-MAS _first_boot_init), recorded in mas-avd.json:
// Bluetooth off, no immersive-mode hint, phone apps disabled, the light launcher, the renderer. A failed item leaves
// initialized=false and the next boot tries again.
func InitializeSDK(ctx context.Context, r *root.Root, i int, gpuMode, graphics string, log *logx.Logger, ops ClassicInitialization) {
	log.Infof("ModAVD 实例 %d 首次开机，正在初始化", i)
	var failures []string

	// Wi-Fi is not turned off here: every boot turns it on with the fastpath (setupNetwork)
	if res := ops.Basic(); res.Code != 0 {
		failures = append(failures, "基础设置: "+res.Out)
	}
	if err := ops.DisablePreinstalled(); err != "" {
		failures = append(failures, err)
	}

	launcher := ops.Launcher()

	// Only SDK Next launches use a configurable GPU mode.
	renderer, software, _ := ops.Renderer(gpuMode)
	if ctx.Err() != nil {
		// the commands above were cut short: do not record a half run, the next boot does it again
		return
	}

	if err := RecordInitialization(r, i, len(failures) == 0, launcher, renderer, software, gpuMode, graphics, failures); err != nil {
		log.Warnf("ModAVD 实例 %d 初始化结果没写进 mas-avd.json，下次开机重做: %v", i, err)
	}
	if len(failures) > 0 {
		log.Warnf("ModAVD 实例 %d 初始化有失败项，下次开机重试: %s", i, contract.PyList(failures))
	} else {
		log.Infof("ModAVD 实例 %d 初始化完成（桌面: %s）", i, launcher)
	}
}

// DisableBluetoothWithDataAlerts overlaps two independent first-boot steps.
// The alert policy handles its own warnings. Join both before checking the
// package list, even on cancellation, and carry Bluetooth errors into setup.
func DisableBluetoothWithDataAlerts(trace *diag.BootTrace, disable func() adb.Result, alerts func()) *adb.Result {
	var wg sync.WaitGroup
	wg.Go(func() { trace.Run("data-alerts", alerts) })
	res := disableBluetooth(trace, disable)
	wg.Wait()
	return res
}

func disableBluetooth(trace *diag.BootTrace, disable func() adb.Result) *adb.Result {
	span := trace.Begin("bluetooth-disable")
	res := disable()
	if res.Code != 0 {
		span.End("error")
	} else {
		span.End("ok")
	}
	return &res
}

// InitializeNext runs the one-time setup once existing privilege and process
// checks have completed. Check must confirm the attempt has not been interrupted.
func InitializeNext(rootDir *root.Root, i int, log *logx.Logger, trace *diag.BootTrace, input NextInput, ops NextInitialization) error {
	log.Infof("ModAVD 实例 %d 首次开机，正在初始化（新引擎）", i)
	var failures []string
	if input.LinkerUnknown {
		// Not written as a finished setup: the next start checks the mount again.
		failures = append(failures, "linker64 符号名补丁挂没挂上不确定（再运行一次 start 核对）")
	}
	res := input.BluetoothResult
	if res == nil {
		res = disableBluetooth(trace, ops.Basic)
	}
	if res.Code != 0 {
		failures = append(failures, "关闭蓝牙: "+res.Out)
	}
	if err := ops.Check(); err != nil {
		return err
	}
	// The rest of the first-boot setup, in the order the user sees it: apps gone,
	// launcher, renderer, orientation, language/time zone. A failed one is kept in
	// initErrors for the next boot and never stops this one.
	debloat := trace.Begin("first-boot-debloat")
	if f := ops.DisablePreinstalled(); f != "" {
		debloat.End("error")
		failures = append(failures, f)
	} else {
		debloat.End("ok")
	}
	// A root without the launcher APK is no failure to record, as in classic firstBootInit (the record says
	// "pixel" and the next boot's ensure step tries again). An install that fails with the APK there is one.
	launcher := "pixel"
	if ops.LauncherAvailable() {
		launch := trace.Begin("launcher-install")
		launcher = ops.Launcher()
		if launcher != guesthome.Package {
			launch.End("error")
			failures = append(failures, "安装应用列表桌面失败（桌面仍是原生 Pixel）")
		} else {
			launch.End("ok")
		}
	}
	gpuMode := ops.GPUConfig()
	renderTiming := trace.Begin("renderer-check")
	renderer, software, rendererOK := ops.Renderer(gpuMode)
	if rendererOK {
		renderTiming.End("observed")
	} else {
		renderTiming.End("unconfirmed")
	}
	// The setting is recorded only from a read that gave a renderer on a boot this process launched with it: a
	// taken-over qemu may run another setting, and an empty read is no detection at all. Without the record the next
	// launched boot reads again (recheckRenderer, ModAVD/ModAVD#612).
	recordedGpuMode := ""
	if rendererOK && input.Launched {
		recordedGpuMode = gpuMode
	}
	rotate := trace.Begin("orientation")
	if err := ops.Orientation(); err != nil {
		rotate.End("error")
		failures = append(failures, err.Error())
	} else {
		rotate.End("returned")
	}
	zone := trace.Begin("time-zone")
	if err := ops.Zone(); err != nil {
		zone.End("error")
		failures = append(failures, fmt.Sprintf("实例 %d 没能记下时区已设置，下次开机再设一次: %v", i, err))
	} else {
		zone.End("returned")
	}
	if input.Rooted {
		regional := trace.Begin("language")
		if err := ops.Language(); err != nil {
			regional.End("error")
			failures = append(failures, fmt.Sprintf("实例 %d 语言设置未完成，下次继续: %v", i, err))
			if errs.OutputOf(err) != "" {
				log.Infof("%s", errs.LogText(err))
			}
		} else {
			regional.End("returned")
		}
	}
	if err := ops.Check(); err != nil {
		return err
	}
	// No graphics backend: only Linux has a choice, and its first boot is InitializeSDK.
	if err := RecordInitialization(rootDir, i, len(failures) == 0, launcher, renderer, software, recordedGpuMode, "", failures); err != nil {
		log.Warnf("ModAVD 实例 %d 初始化结果没写进 mas-avd.json，下次开机重做: %v", i, err)
	}
	if len(failures) == 0 {
		// The debloat manifest version is recorded only with a setup that had no failure: a failed step keeps
		// initialized=false and the next boot redoes the first boot, the debloat included.
		ops.RecordPreinstalled()
	}
	if len(failures) > 0 {
		log.Warnf("ModAVD 实例 %d 初始化有失败项，下次开机重试: %s", i, contract.PyList(failures))
	} else {
		log.Infof("ModAVD 实例 %d 初始化完成（新引擎，日志 %s）", i, input.LogPath)
	}
	return nil
}

// RecordInitialization merges the first-boot result into instances.<i> like AUTO-MAS update_instance_meta: existing keys
// keep their place, new ones are appended in its keyword order. gpuMode is the render setting
// (avd.Instance.GPUMode) the renderer detection was made with, recorded next to it so a later boot can tell whether it has to
// read the renderer again (ModAVD/ModAVD#612); "" records no such key (the classic engine has no render setting).
// graphics is the backend of that boot (avd.Instance.BootGraphics), "" where none was chosen.
// A renderer read that gave nothing (renderer "") records nothing about the renderer: an empty reading is not a
// detection, and overwriting a good record with it would make the next boot skip its retry.
func RecordInitialization(r *root.Root, i int, ok bool, launcher, renderer string, software bool, gpuMode, graphics string, failures []string) error {
	return r.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		errsList := make([]*jsonord.Value, len(failures))
		for k, f := range failures {
			errsList[k] = jsonord.NewString(f)
		}
		meta.Set("initialized", jsonord.NewBool(ok))
		meta.Set("initializedAt", jsonord.NewString(root.NowISO()))
		meta.Set("launcher", jsonord.NewString(launcher))
		if renderer != "" {
			meta.Set("renderer", jsonord.NewString(renderer))
			meta.Set("softwareRenderer", jsonord.NewBool(software))
			if gpuMode != "" {
				meta.Set("gpuMode", jsonord.NewString(gpuMode))
				if graphics != "" || meta.Get("graphicsBackend") != nil {
					meta.Set("graphicsBackend", jsonord.NewString(graphics))
				}
			}
		}
		meta.Set("initErrors", jsonord.NewArray(errsList...))
		if launcher == guesthome.Package {
			if l, err := r.PackagedLauncher(); err == nil {
				meta.Set("launcherVersionCode", jsonord.NewInt(l.VersionCode))
			}
		}
		return nil
	})
}
