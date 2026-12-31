package emu

// The new engine's own after-boot setup (B5, ENGINE-DESIGN §3.3c).

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/guesttune"
	"modavd/internal/emu/hostsched"
	emuinstallerx "modavd/internal/emu/installerx"
	"modavd/internal/emu/ksu"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/instsettings"
)

// afterBootNext first checks KernelSU on rooted Play images and can request
// a restart before setup, which create normally does without (createGoesOn).
// A boot that stays gets its qemu tuned on the host
// (tuneNextHost). It checks the host IME on every completed boot.
// On the first boot it disables
// Bluetooth (its stack otherwise keeps a core busy), disables the preinstalled
// apps the image has, installs the list launcher, records the renderer, locks
// the orientation and applies a pending language/time zone, then records the
// instance as initialized. Later boots check the launcher, reapply the
// orientation policy, finish a pending language/time zone and catch up the
// preinstalled-app manifest (nextDebloatCatchUp). The caller handles
// launch prefetch and automatic trim after this setup succeeds.
func (m *Manager) afterBootNext(ctx context.Context, inst *avd.Instance, mode bootSetup, orientation, logPath string,
	prog *progressor, rooted bool, settings instsettings.Settings, startCapture func()) (afterBootResult, error) {
	var r afterBootResult
	trace := bootTiming(ctx)
	i := inst.Index
	appRoot := settings.NextAppRoot
	// A value next_app_root does not take is dropped to auto (off), but that fallback is no choice: acting on it
	// could revoke grants and restart an instance the person authorized.
	appRootInvalid := settings.Invalid(instsettings.KeyNextAppRoot)
	p, running, err := afterBootFindQemu(m, i)
	if err != nil {
		return r, err
	}
	if m.bootStopped(i, p) {
		return r, errBootStopped
	}
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	beginPackages := func() (func() string, context.CancelFunc) {
		sample := trace.Begin("first-boot-package-list")
		disable, cancel := m.guestTune().BeginNextDebloat(ctx, i, nextPreinstalledPolicy)
		sample.End("returned")
		return disable, cancel
	}
	var disable func() string
	var sampled time.Time
	var creating bool
	disableBluetooth := func() adb.Result { return m.shell(ctx, i, "svc bluetooth disable", 0) }
	var bluetooth *adb.Result
	firstBootProgress := func() {
		prog.needReady()
		prog.emit("first_boot", fmt.Sprintf("实例 %d：新引擎首次开机，关蓝牙", i), progressFirstBoot)
	}
	needConsoleFallback := rooted
	if !rooted {
		var state string
		if running && !settings.Unreadable() && !appRootInvalid {
			state, err = m.appRootService().SettleCleared(inst, p)
			if err != nil {
				m.Log.Warnf("实例 %d 应用 root 设置尚未生效：%v", i, err)
			}
		} else {
			state, _ = readAppRoot(inst)
		}
		if appRoot {
			m.Log.Warnf("给应用 root 需要 KernelSU，请将 next_kernelsu 改为 on 或 auto 并重新开机")
		} else if state != "" && !appRootInvalid {
			m.Log.Warnf("待清除授权并重启，需带 KernelSU 开机")
		}
		m.Log.Infof("实例 %d 没带 root 底座，跳过 linker64 别名、语言设置、原生桌面移除、内核日志调节和应用启动预读", i)
	} else if inst.NextPlay() {
		ksu := trace.Begin("kernel-su")
		boot, err := m.ensureNextKernelSU(ctx, inst, mode, prog, settings.NextBalloon != "off", settings.NextMinitouch != "off" || settings.NextWiFi != "off")
		ksu.Finish(err)
		if err != nil {
			if ctx.Err() != nil {
				return r, ctxErr(ctx)
			}
			if errs.CodeOf(err) == errs.NotReady {
				return r, err
			}
			return r, errs.WithBootResult(
				errs.WrapCause(errs.LaunchFailed, err, "新引擎未能完成 KernelSU 设置：%s"),
				errs.BootResultKernelSUSetupFailed)
		}
		// Only a boot this start launched may be restarted for a KernelSU
		// or app root change: a take-over runs an instance somebody may be
		// using, so pending work stays recorded and is reported instead.
		// Installation can wait until the module is active.
		mayRestart := mode == setupLaunched
		restart, revoked := boot.restart, false
		r.bootTraceReason = boot.bootTraceReason
		switch {
		case !running:
			// Without the process there is no identity to record a
			// revocation under: leave the state alone.
			if state, _ := readAppRoot(inst); state != "" || appRoot {
				m.Log.Warnf("实例 %d 读不到模拟器进程，应用 root 设置这次不动", i)
			}
		case settings.Unreadable():
			m.Log.Warnf("实例 %d 的 %s 读不了，应用 root 设置这次不动", i, instsettings.FileName)
		case appRootInvalid:
			m.Log.Warnf("实例 %d 的 %s 里 next_app_root 键名或值有误，应用 root 设置这次不动；请在 [guest] 下写 true / false / auto", i, instsettings.FileName)
		case restart && appRoot:
		default:
			appRootTiming := trace.Begin("app-root-sync")
			revoke, err := m.syncAppRoot(ctx, inst, p, appRoot, mayRestart)
			appRootTiming.Finish(err)
			if err != nil {
				if errs.OutputOf(err) != "" {
					m.Log.Infof("%s", errs.LogText(err))
				}
				m.Log.Warnf("实例 %d 应用 root 设置尚未生效：%v", i, err)
				// Even an enabled switch may have a pending revocation.
				var installErr *appRootInstallError
				if !errors.As(err, &installErr) {
					return r, err
				}
			}
			if revoke && r.bootTraceReason == "" {
				r.bootTraceReason = "app-root-change"
			}
			restart, revoked = restart || revoke, revoke
		}
		translator, err := m.setupTranslator(ctx, inst, mode, restart, prog)
		if err != nil {
			return r, err
		}
		if translator.Restart && !restart {
			restart, r.bootTraceReason = true, translator.TraceReason
		}
		r.translatorFallback = translator.Fallback
		installer, err := m.setupNextInstaller(ctx, inst, mode, prog)
		if err != nil {
			return r, err
		}
		if installer && !restart {
			restart, r.bootTraceReason = true, "installer-switch"
		}
		// What is left only puts staged modules to use, which the shutdown at the end of create and the first start
		// do anyway. Taking back app root and leaving a broken translator cannot wait for that.
		if restart && !revoked && !translator.Restart && m.createGoesOn(ctx, inst, mode, settings) {
			restart, r.bootTraceReason = false, ""
			r.modulesStaged = boot.restart
			trace.Event("cold-restart", "skipped reason=creating")
			m.Log.Infof("实例 %d 的模块已装好，第一次开机时生效，新建过程不再为此重启", i)
		}
		if restart {
			r.nextRestart = true
			return r, nil
		}
		needConsoleFallback = !boot.consoleQuiet
		if mode == setupLaunched && !r.modulesStaged {
			ksuService := m.ksuService()
			ksuService.CheckBootModel(ctx, inst)
			ksuService.CheckBootNames(ctx, inst, settings)
		}
		r.nextServices = boot.services
		if inst.Engine.Runtime().Process == engine.WindowsNextProcess {
			// Only a fresh launch past the restart decision can use the network
			// setup to space out two reads. No packages change until after Bluetooth.
			initialized := mode == setupLaunched && m.initialized(i)
			if mode == setupLaunched && !initialized {
				var cancel context.CancelFunc
				disable, cancel = beginPackages()
				defer cancel()
				sampled = time.Now()
				creating = m.creationAttempt().IsCreating(i)
			}
			wifi := func() {
				trace.Run("wifi", func() {
					if r.modulesStaged {
						m.guestTune().SaveNextWiFi(ctx, i)
					} else {
						m.guestTune().SetupNextWiFi(ctx, i)
					}
				})
			}
			alerts := func() { m.guestTune().SetupNextDataAlerts(ctx, i) }
			if initialized && settings.NextWiFi != "off" {
				// Wi-Fi and mobile data policy are independent of launcher and
				// keyboard checks. Join before captive portal setup and readiness.
				var network sync.WaitGroup
				network.Go(func() {
					wifi()
					if ctx.Err() == nil {
						trace.Run("data-alerts", alerts)
					}
				})
				defer network.Wait()
			} else {
				if settings.NextWiFi != "off" {
					wifi()
				}
				if creating {
					firstBootProgress()
					bluetooth = emuboot.DisableBluetoothWithDataAlerts(trace, disableBluetooth, alerts)
				} else if mode == setupLaunched || mode == setupNextRebooted {
					trace.Run("data-alerts", alerts)
				}
			}
		}
	}
	// Before the setup, which then runs at the raised priority too.
	trace.Run("host-scheduling", func() { m.tuneNextHost(inst, p, running, logPath, settings) })
	// The Play module normally binds before zygote. A pending module
	// update may still need the namespace mount.
	// EnsureLinkerAlias logs a failure and the boot goes on without it. An
	// unconfirmed mount is not proof that the alias is in effect: the result
	// carries it to the start's own interception, which does not report the
	// instance as ready (start.go).
	// Only games need the alias: a create waiting for its first start to
	// activate the module runs none.
	linkerUnknown := false
	if rooted && !r.modulesStaged {
		alias := trace.Begin("linker-alias")
		linkerUnknown = m.EnsureLinkerAlias(ctx, inst) == linkerAliasUnknown
		if linkerUnknown {
			alias.End("unconfirmed")
		} else {
			alias.End("returned")
		}
	}
	r.LinkerAliasUnknown = linkerUnknown
	if linkerUnknown {
		m.Log.Warnf("ModAVD 实例 %d linker64 符号名补丁挂没挂上不确定，这次开机按未确认处理；再运行一次 start 会重新核对", i)
	}
	if m.initialized(i) {
		m.afterBootNextChecks(ctx, inst, settings, mode, orientation, rooted)
		// Buffer setup holds the instance config lock. Finish orientation
		// and the other config writes before starting it alongside host IME.
		if rooted && inst.NextPlay() && mode == setupLaunched && running &&
			inst.Engine.Runtime().Process == engine.WindowsNextProcess && !m.creationAttempt().IsCreating(i) {
			startCapture()
		}
		return m.afterBootNextHostIme(ctx, i, prog, r, needConsoleFallback)
	}
	if bluetooth == nil {
		firstBootProgress()
	}
	// A slow network or linker check can consume the whole list deadline.
	// Discard a stale sample and start both normal budgets here instead.
	if disable == nil || time.Since(sampled) > 2*nextPreinstalledPolicy.ListInterval {
		var cancel context.CancelFunc
		disable, cancel = beginPackages()
		defer cancel()
	}
	if err := emuboot.InitializeNext(m.Root, i, m.Log, trace, emuboot.NextInput{
		Rooted: rooted, Launched: mode == setupLaunched, LinkerUnknown: linkerUnknown, LogPath: logPath,
		BluetoothResult: bluetooth,
	}, emuboot.NextInitialization{
		ClassicInitialization: emuboot.ClassicInitialization{
			Basic:               disableBluetooth,
			DisablePreinstalled: disable,
			Launcher:            func() string { return m.guestHome().Install(ctx, i, inst.Engine, rooted) },
			Renderer:            func(mode string) (string, bool, bool) { return m.guestTune().RendererState(ctx, inst, settings, mode) },
		},
		Check: func() error {
			if err := ctxErr(ctx); err != nil {
				return err
			}
			if m.bootWindowClosingFor(i, p) {
				return errBootClosing
			}
			return nil
		},
		LauncherAvailable: func() bool {
			_, err := m.Root.PackagedLauncher()
			if err != nil {
				m.Log.Warnf("实例 %d 的应用列表桌面文件缺失或校验失败，请检查整包：%v", i, err)
				return false
			}
			return true
		},
		GPUConfig:          func() string { return inst.GPUMode(settings) },
		Orientation:        func() error { return m.setupOrientation(ctx, inst, orientation) },
		Zone:               func() error { return m.applyZoneOnce(i, mode) },
		Language:           func() error { return m.applyRegional(ctx, i, mode) },
		RecordPreinstalled: func() { m.guestTune().RecordPreinstalledVersion(i) },
	}); err != nil {
		return r, err
	}
	r.FirstBoot = true
	return m.afterBootNextHostIme(ctx, i, prog, r, needConsoleFallback)
}

// tuneNextHost is the host scheduling of the classic setup (step 1) for the new engine: the priority, the L3 group on
// X3D parts and Windows' power throttling of p, the qemu-system process that runs the guest, not its launcher. On every
// completed boot, a take-over included, as on classic; without the process there is nothing to tune, and one that has
// exited since is refused by its start time. The spare capacity Tune returns sizes the classic guest busy loops
// (SetupIdlepoll), which this engine does not run.
func (m *Manager) tuneNextHost(inst *avd.Instance, p host.Process, running bool, logPath string, settings instsettings.Settings) {
	if !running || inst.Engine.Runtime().Process != engine.WindowsNextProcess {
		return
	}
	cores, ok := inst.CPU()
	if !ok || cores <= 0 {
		cores = avd.DefaultCPU
	}
	nextHostTune(hostsched.BootSession{Next: true, Root: m.Root, Index: inst.Index, LogPath: logPath, Log: m.Log}, p, cores, settings)
}

// nextHostTune applies it; a variable for the tests.
var nextHostTune = func(session hostsched.BootSession, p host.Process, cores int, settings instsettings.Settings) {
	session.Tune(p, true, cores, settings)
}

// nextKernelConsoleQuiet lowers the guest console log level to 3 once Android is up: the engine runs with
// -show-kernel (launch_next.go), so everything the console prints lands in the emulator log. Up to here that is
// the boot, which is what a guest dying before adb leaves; after it the API 37 image keeps printing (servicemanager
// asks for a UWB service about once a second, about 0.8 KB/s, measured 12-15). Level 3 keeps only critical and
// worse (a panic, an oops) and stopped the growth on a real instance.
// nextKernelConsoleTimeout bounds quietNextKernelConsole (the command returns at once on a booted guest).
var nextKernelConsoleTimeout = 5 * time.Second

const nextKernelConsoleQuiet = "su 0 sh -c '" + nextPrintkWrite + "'"

// Fall back for a staged module update, a missing or late hook, or an unreadable
// level. As before, this is optional and bounded, after the required setup.
func (m *Manager) quietNextKernelConsole(ctx context.Context, i int) {
	if res := m.shell(ctx, i, nextKernelConsoleQuiet, nextKernelConsoleTimeout); res.Code != 0 {
		m.Log.Warnf("实例 %d 没能调低客体内核控制台的日志级别，模拟器日志会一直变大: %s", i, orText(tail(res.Out, 200), "无输出"))
	}
}

// afterBootNextHostIme runs the steps every completed boot needs, a take-over
// included, as on classic: the persistent settings (7 and 7b,
// setupPersistentSettings, which adb shell may write without root), the
// next engine's permanent adb authorization setting, the install-sources app
// op (7c, allowInstallSources) and the host IME check. All
// are optional, so they run after the required
// setup and checks: a slow install can never use up a create's time budget
// before the first-boot record is written. The IME result describes the default
// keyboard only and never decides whether initialization succeeded; a
// cancellation is still passed on.
func (m *Manager) afterBootNextHostIme(ctx context.Context, i int, prog *progressor, r afterBootResult, needConsoleFallback bool) (afterBootResult, error) {
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	trace := bootTiming(ctx)
	if needConsoleFallback {
		trace.Run("kernel-console-fallback", func() { m.quietNextKernelConsole(ctx, i) })
	}
	trace.Run("persistent-settings", func() { m.setupPersistentSettings(ctx, i) })
	trace.Run("next-adb-auth", func() { m.disableNextADBAuthExpiry(ctx, i) })
	m.allowInstallSources(ctx, i)
	trace.Run("host-ime", func() { r.HostIME = m.setupNextHostIme(ctx, i, prog) })
	prog.readyStep(readyStepTune)
	return r, ctxErr(ctx)
}

// disableNextADBAuthExpiry turns off Android's default seven-day expiry of an
// adb authorization. The key stays in the guest's adb_keys across boots, but
// Android only refreshes authorization when it is granted, not on later
// connections. Writing this global setting makes future boots keep it. It is
// an optional setting: a failure is logged with the exit code and bounded
// output, then retried on the next boot, without failing a boot that is up.
func (m *Manager) disableNextADBAuthExpiry(ctx context.Context, i int) {
	if ctx.Err() != nil {
		return
	}
	res := m.shell(ctx, i, nextADBAuthExpiryCommand, 0)
	if ctx.Err() != nil {
		return
	}
	if res.Code != 0 {
		m.Log.Warnf("实例 %d 设置 adb 授权不过期失败（settings put global adb_allowed_connection_time 0，退出码 %d）：%s；下次开机会继续尝试",
			i, res.Code, orText(tail(res.Out, 200), "无输出"))
	}
}

const nextADBAuthExpiryCommand = "settings put global adb_allowed_connection_time 0"

// afterBootNextChecks runs on every boot of an initialized next instance. The
// launcher check is how an instance initialized before the new engine had a
// launcher catches up; the orientation policy and a pending language or time
// zone are applied as on classic. The debloat catch-up (nextDebloatCatchUp)
// runs only on a fresh boot; the renderer re-read of recheckRenderer
// (ModAVD/ModAVD#612) runs only on a boot this start launched, never on a
// taken-over qemu (a guest reboot inside it included). Even an interrupted
// setup can have a user app in front when a later start takes over.
func (m *Manager) afterBootNextChecks(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, mode bootSetup, orientation string, rooted bool) {
	i := inst.Index
	trace := bootTiming(ctx)
	trace.Run("launcher-check", func() { m.guestHome().EnsureNext(ctx, inst, mode == setupLaunched, rooted) })
	if mode == setupLaunched {
		trace.Run("renderer-recheck", func() { m.guestTune().RecheckRenderer(ctx, inst, settings) })
	}
	if mode != setupAdopted {
		rotate := trace.Begin("orientation")
		if err := m.setupOrientation(ctx, inst, orientation); err != nil {
			rotate.End("error")
			m.Log.Warnf("%s", err)
			if errs.OutputOf(err) != "" {
				m.Log.Infof("%s", errs.LogText(err))
			}
		} else {
			rotate.End("returned")
		}
	}
	zone := trace.Begin("time-zone")
	if err := m.applyZoneOnce(i, mode); err != nil {
		zone.End("error")
		m.Log.Warnf("实例 %d 没能记下时区已设置，下次开机再设一次: %v", i, err)
	} else {
		zone.End("returned")
	}
	if rooted {
		regional := trace.Begin("language")
		if err := m.applyRegional(ctx, i, mode); err != nil {
			regional.End("error")
			m.Log.Warnf("实例 %d 语言设置未完成，下次继续: %v", i, err)
			if errs.OutputOf(err) != "" {
				m.Log.Infof("%s", errs.LogText(err))
			}
		} else {
			regional.End("returned")
		}
	}
	if mode == setupLaunched || mode == setupNextRebooted {
		trace.Run("debloat-catch-up", func() { m.guestTune().CatchUpPreinstalled(ctx, i, nextPreinstalledPolicy) })
	}
}

// Tests shorten the same policy used by the real first-boot and catch-up calls.
var nextPreinstalledPolicy = guesttune.DefaultDebloatPolicy()

var translatorProbeRetry = 2 * time.Second

// setupNextInstaller checks which package installer this boot has and stages the chosen one. restart: a cold restart
// puts it to use; a new instance shares the one its KernelSU setup needs anyway.
func (m *Manager) setupNextInstaller(ctx context.Context, in *avd.Instance, mode bootSetup, prog *progressor) (restart bool, err error) {
	if mode == setupAdopted {
		return false, nil
	}
	trace := bootTiming(ctx).Begin("installer-check")
	restart, err = m.installerXService().SetupNext(ctx, in, installerPlanOf(ctx),
		emuinstallerx.NextSetup{Launched: mode == setupLaunched, ProbeRetry: translatorProbeRetry}, rootKSUProgress{prog})
	trace.Finish(err)
	return restart, err
}

// A plain adoption leaves the guest alone. An unfinished setup may verify
// the guest, but only a boot we launched can install a module or restart.
func (m *Manager) setupTranslator(ctx context.Context, in *avd.Instance, mode bootSetup, restarting bool, prog *progressor) (ksu.TranslatorBoot, error) {
	if mode == setupAdopted {
		return ksu.TranslatorBoot{}, nil
	}
	return m.ksuService().SetupTranslator(ctx, in, translatorPlanOf(ctx), ksu.TranslatorSetup{
		Launched: mode == setupLaunched, Restarting: restarting, ProbeRetry: translatorProbeRetry,
	}, rootKSUProgress{prog})
}
