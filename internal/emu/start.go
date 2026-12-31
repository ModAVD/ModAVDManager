package emu

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	emubridge "modavd/internal/emu/bridge"
	emudiag "modavd/internal/emu/diag"
	"modavd/internal/emu/game"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/emu/hostsched"
	"modavd/internal/emu/ksu"
	emuwindow "modavd/internal/emu/window"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/guestctl"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// startFindQemu is how Start looks for the instance's qemu (m.findQemu, always the real scan); a test replaces it to
// have Start find one running.
var startFindQemu = (*Manager).findQemu

// Tests stand in for the host checks, launcher and detached watch on a cold start.
var startPrepareLaunch = (*Manager).prepareLaunch
var spawnBootProcess = host.StartOrphan

// The immediate second boot of a Play create has just written and synced
// this overlay. Don't reread its first 2 GiB by default. A normal start or
// the first boot of a resumed create can still encounter a cold disk.
func (opt StartOptions) skipWarmPrefetch(settings instsettings.Settings) bool {
	return opt.creating && opt.nextRestarted && settings.Source(instsettings.KeyDataPrefetch) == instsettings.Auto
}

// Start boots instance i (or adopts it when already running), runs the per-boot setup and, once, the first-boot
// setup, and returns when the instance is online. See StartOptions / StartResult.
//
// Port of AUTO-MAS AvdManager.open (without launching an app): one start per instance at a time, and a start waits
// for a stop of the same instance to finish first (otherwise it would take an instance that is shutting down for a
// running one). A guest that is powering off without a stop of ours (the window's ×, AUTO-MAS's own close) is waited
// for the same way: its qemu has to exit first, then the instance boots again (see guestShuttingDown). Already
// running: no launch; the boot wait and the per-boot steps run again, the guest library fixes are only checked
// (mounting them restarts zygote and would end the apps running on it). On cancel the emulator is left running: ending qemu without
// a guest shutdown is a power cut.
//
// Unlike AUTO-MAS (one long-running process), a start here can end before its setup is done: an MCP call cancelled,
// a boot slower than the timeout. A start that launches qemu therefore leaves the setup marker (setupMarkerPath) on
// disk until the whole after-boot setup has run; a later start that adopts that same qemu process before the marker's
// deadline (setupMarkerWindow after qemu started: the launching start's own boot timeout counts) does the setup as on
// a fresh boot, and the error of the interrupted start names that deadline. The guest may be in use by then all the
// same (AUTO-MAS adopted it and launched a game, an MCP client went on with shell / install_apk, a CLI user pressed
// Ctrl+C on a slow start --window and started playing), so that start mounts the guest library fixes (a zygote
// restart, ending every app) only while no app is in the foreground and no install holds the guest lock; otherwise it leaves the
// marker, warns and reports SetupPending.
//
// A classic start that finishes records the guest boot it set up and leaves a boot watch on its qemu (bootwatch.go): when
// the guest reboots on its own (qemu stays), the watch runs this start again, and so does any start that finds the
// recorded boot_id changed. The per-boot steps then run again and the guest library fixes are owed as above.
//
// With opt.Launch, the app is opened once all of that is done (appctl.go). The name is checked first, so a bad one
// boots nothing; an app that cannot be opened leaves the instance up and is reported in StartResult.App.
func (m *Manager) Start(ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
	if opt.Launch != nil {
		target := *opt.Launch
		if err := target.Validate(); err != nil {
			return nil, err
		}
		opt.Launch = &target
		opt.prefetchPackage = target.Package
	}
	if opt.WaitGame && !opt.Game || opt.Game && (!opt.Window || opt.Headless || opt.Launch == nil) {
		return nil, errs.New(errs.InvalidArgument, "游戏会话需要带窗口启动并指定应用")
	}
	independent := opt.Window && engine.Next.Runtime().UsesDisplaySession()
	if independent {
		opt.display = configuredNextDisplay()
	}
	if opt.Game {
		if !game.Supported(opt.display != nil) {
			return nil, errs.New(errs.Unsupported, "当前环境不支持带窗口启动游戏")
		}
		return m.startGame(ctx, i, opt)
	}
	res, err := m.bootAndCount(ctx, i, opt)
	if err != nil || opt.Launch == nil || res == nil {
		return res, err
	}
	res.App = m.openApp(ctx, i, *opt.Launch)
	return res, nil
}

// Failure to present a window says nothing about whether Android booted.
// Keep the public launch_failed code without reporting a failed boot.
var errGameWindow = errors.New("game window unavailable")

func gameWindowError() error {
	return errs.Wrap(errs.LaunchFailed, errGameWindow, "未能确认模拟器窗口，未启动游戏")
}

// Count before opening an app or waiting for its exit on either path.
func (m *Manager) bootAndCount(ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
	res, err := startBootedStep(m, ctx, i, opt)
	m.countBoot(i, res, err)
	return res, err
}

// startBootedStep is the boot part of Start; a test replaces it.
var startBootedStep = (*Manager).startBooted

// startInstanceStep lets a fixture model boot I/O while exercising real nested restart and cleanup.
var startInstanceStep = (*Manager).start

// startBridgeWanted uses the instance that passed requireBootableEngine. A second
// metadata read could silently turn a Next boot into a classic bridge decision.
func (m *Manager) startBooted(ctx context.Context, i int, opt StartOptions) (result *StartResult, retErr error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	t0 := time.Now()
	inst, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	// Every boot goes through here (manual start, create's setup and --resume, a
	// clone's start, the bridge's boots, the boot watch): refuse an engine this
	// version cannot boot before any file, overlay or state is touched.
	if err := requireBootableEngine(inst); err != nil {
		return nil, err
	}
	// Require the Linux window before either starting QEMU or attaching
	// to a running instance. Headless boots (including create) need no Qt.
	rt := inst.Engine.Runtime()
	if rt.Process == engine.DarwinNextProcess {
		snapshot, err := m.Root.SnapshotRuntime()
		if err != nil {
			return nil, err
		}
		m = m.withRuntime(snapshot)
	}
	if rt.Process == engine.DarwinNextProcess && !macNextConfig(inst) {
		return nil, errs.New(errs.Unsupported, "macOS Next 需要 Android 17 Google Play arm64-v8a 实例配置")
	}
	if opt.Window && rt.Window == engine.WindowNone && opt.display == nil {
		return nil, errs.New(errs.Unsupported, "此 macOS 配置不支持带窗口启动，请选择后台启动")
	}
	if opt.Window && rt.Window == engine.WindowManager && root.CurrentPlatform().Linux() {
		if err := emuwindow.Problem(m.Root); err != nil {
			return nil, err
		}
	}
	trace := bootTiming(ctx)
	moduleSetup := rt.Setup == engine.SetupModules
	if trace != nil && (!moduleSetup || trace.Instance() != i) {
		trace = nil
		ctx = context.WithValue(ctx, bootTraceKey{}, trace)
		opt.bootTraceReason = ""
	}
	if moduleSetup && trace == nil {
		trace = newBootTrace(t0, newRound(), i)
		ctx = context.WithValue(ctx, bootTraceKey{}, trace)
		trace.Mark(0, t0, "request", "start")
		defer func() { trace.Finish(m.Root.LogsDir(), retErr) }()
	}
	m.RecoverOverlay(i)
	if opt.installerXStockRecovery {
		if !m.installerXStockRecoveryReady(i) {
			return nil, installerXRecoveryError(i, "false", errInstallerXUnsafe)
		}
	} else if opt.watchQemu == nil {
		if err := m.installerXPendingError(i); err != nil {
			return nil, err
		}
	}
	if opt.creating && m.creationAttempt().Canceled(i) {
		return nil, errs.New(errs.Canceled, "新建初始化已被关机打断")
	}
	// A new instance boots only for create's own setup until that is done (createinit.go); the boot watch of that
	// boot's qemu may adopt it again.
	if !opt.creating && !opt.installerXStockRecovery && opt.watchQemu == nil {
		if err := m.creationAttempt().RequireReady(i, "不能开机"); err != nil {
			return nil, err
		}
	}
	col := &logx.Collector{}
	mm := m.withLog(col.Sink())
	// The execution bridge (bridge.go): an instance this start launches gets its boot marker first (bridgeMarker).
	bridge := startBridgeWanted(inst, opt)
	var ownTask *bridgeBoot // the task this start owns (not one it runs a boot of)
	if ownsBridgeTask(opt) && (bridge || m.lockHeld(i, bridgeTaskLock)) {
		// One startup task per instance (emubridge.go): a start waits for another one's task (its restarts, its boot
		// screen) to end. Only the task's own lock: a stop is not held up by it.
		lock, err := m.lock(ctx, i, bridgeTaskLock, startLockWait, "另一次开机任务尚未结束")
		if err != nil {
			return nil, err
		}
		defer lock.Unlock()
		if bridge {
			task := m.newBridgeBoot(i, bridgeBootState{Round: newRound(), Step: "launch"}, opt.Progress)
			task.Publish()
			defer func() {
				if result != nil {
					result.TotalSeconds = time.Since(t0).Seconds()
				}
				task.finish(result, retErr)
			}()
			opt.bridgeBoot, opt.Progress, ownTask = task, task.Progress, task
			ctx = context.WithValue(ctx, bridgeBootContextKey{}, task)
		} else {
			// what a task whose start was killed left behind
			m.clearBridgeBoot(i)
			lock.Unlock()
		}
	}
	if ownTask != nil && m.bridgeRecoveryPending(i) {
		opt.retrySnapshot, err = ownTask.resumeUpdate(ctx)
		if err != nil {
			if ctx.Err() != nil && m.bridgeRecoveryPending(i) && !m.installerXPending(i) && errs.DetailsOf(err)[errs.BridgeRecovery] == "" {
				return nil, emubridge.RecoveryError(i, err, "")
			}
			return nil, err
		}
		if snap := opt.retrySnapshot; snap != nil && snap.RetryBoot {
			return m.confirmBridgeBoot(ctx, i, opt, snap)
		}
	}
	opt.bridgeMarker = bridge
	// A launch that is known to be followed by the bridge's install and cold boots only prepares the instance: it is
	// headless, and the window comes with the last boot (afterStartBridge).
	opt.launchHeadless = bridgePrepLaunch(opt, bridge, regularFile(bridgeMarker(m.Root, i)))
	if ownTask != nil {
		ownTask.Prepare(opt.launchHeadless)
	}
	res, err := startInstanceStep(mm, ctx, inst, opt, t0)
	// The reason was for this start only, never for a later bridge restart.
	opt.bootTraceReason = ""
	if err != nil {
		if opt.retrySnapshot != nil {
			return launchedResult(res), emubridge.RecoveryError(i, err, "")
		}
		return launchedResult(res), err
	}
	if snap := opt.retrySnapshot; snap != nil {
		if !res.Launched || bridgeGuestIDHook(m, ctx, i, false) != snap.Previous {
			return nil, m.bridgePendingError(i)
		}
		if err := m.finishBridgeUpdate(i, snap.Previous); err != nil {
			return nil, emubridge.RecoveryError(i, err, "")
		}
		snap.Payload = m.bridgePayloadID()
	}
	res.Warnings = col.Messages()
	if res.nextRestart {
		// Going back to the Google translator is allowed once on top of the setup's own restart.
		if opt.nextRestarted && (!res.translatorFallback || opt.translatorGoogle) {
			return res, errs.WithBootResult(
				errs.New(errs.LaunchFailed, "重启后 KernelSU 设置仍未完成，请检查启动日志"),
				errs.BootResultKernelSUSetupFailed)
		}
		if m.bootStopped(i, res.qemu) {
			return nil, errBootStopped
		}
		opt.nextRestarted = true
		opt.translatorGoogle = opt.translatorGoogle || res.translatorFallback
		if forward := opt.Progress; forward != nil && !opt.creating {
			last := progressIme
			opt.Progress = func(ev Progress) {
				ev.Done = progressIme + (progressTotal-progressIme)*ev.Done/progressTotal
				if ev.Done > last {
					last = ev.Done
					forward(ev)
				}
			}
		}
		if opt.creating {
			opt.stopTraceOrigin = "create-kernelsu-restart"
		}
		opt.bootTraceReason = res.bootTraceReason
		if opt.bootTraceReason == "" {
			opt.bootTraceReason = "kernel-su-setup"
		}
		restartTiming := trace.Begin("cold-restart")
		restarted, err := m.coldRestart(ctx, i, opt, &res.qemu)
		restartTiming.Finish(err)
		if restarted != nil {
			restarted.TotalSeconds = time.Since(t0).Seconds()
			restarted.Warnings = append(res.Warnings, restarted.Warnings...)
		}
		return restarted, err
	}
	res, err = m.afterStartBridge(ctx, i, opt, bridge, res)
	if res != nil && m.bootStopped(i, res.qemu) {
		return nil, errBootStopped
	}
	return res, err
}

func (m *Manager) start(ctx context.Context, inst *avd.Instance, opt StartOptions, t0 time.Time) (*StartResult, error) {
	i := inst.Index
	rt := inst.Engine.Runtime()
	moduleSetup := rt.Setup == engine.SetupModules
	trace := bootTiming(ctx)
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = DefaultBootTimeout
	}
	// how long after qemu started a marker this start writes stays good (a long timeout_s gives a later deadline)
	window := emuboot.Window(timeout)
	prog := &progressor{fn: opt.Progress}
	var stopBefore bootRecord

	if opt.watchQemu != nil {
		startLock, err := m.watchStartLock(i)
		if err != nil {
			return nil, err
		}
		defer startLock.Unlock()
		stopBefore = m.readStoppedQemu(i)
	} else {
		startLock, err := m.lock(ctx, i, "start", startLockWait, "正由另一次启动开机或做开机后设置")
		if err != nil {
			return nil, err
		}
		defer startLock.Unlock()
		stopLock, err := m.lock(ctx, i, "stop", stopLockWait, "正在关机")
		if err != nil {
			return nil, err
		}
		// Stop may have canceled this creation after Start's entry check. Check
		// under its lock; the cancellation watcher need not have run yet.
		if opt.creating && m.creationAttempt().Canceled(i) {
			stopLock.Unlock()
			return nil, errs.New(errs.Canceled, "新建初始化已被关机打断")
		}
		stopBefore = m.readStoppedQemu(i)
		stopLock.Unlock()
	}
	// Publish the start lock first. An idle check either observes it, or
	// finishes stopping the old server before this start can ensure one.
	gate, err := m.adbIdleLock(ctx)
	if err != nil {
		return nil, err
	}
	gate.Unlock()
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	// Check under the start lock too: an update or an interrupted restore may
	// have published a pending record while we waited for another boot.
	if !opt.bridgeRecovery && opt.retrySnapshot == nil && opt.watchQemu == nil && !opt.installerXStockRecovery {
		if err := m.bridgePendingError(i); err != nil {
			return nil, err
		}
	}
	// the instance's modavd.toml, once for this start: the launch and the after-boot setup go by it
	settings := m.bootSettings(inst)
	bridged := inst.NextBridge != "" || opt.nextBridgeAction != ""
	if rt.Process == engine.LinuxNextProcess && (opt.translatorGoogle || bridged) {
		// Only this boot. The saved preference still applies on the next start.
		settings.NextTranslator = "google"
	}
	var bridgeErr error
	inst, bridgeErr = m.prepareNextBridge(inst, &opt, &settings)
	if bridgeErr != nil {
		return nil, bridgeErr
	}
	modules := m.ksuService()
	translator := modules.PlanTranslator(inst, &settings, bridged, opt.translatorGoogle)
	if translator != nil {
		translator.Restarted = opt.nextRestarted
	}
	ctx = context.WithValue(ctx, translatorPlanKey{}, translator)
	installer := m.installerXService().PlanNext(inst, &settings, opt.nextRestarted)
	ctx = context.WithValue(ctx, installerPlanKey{}, installer)
	newStop := func() bool {
		stop := m.readStoppedQemu(i)
		// Use the recorded process even before this start has observed QEMU.
		return stop != stopBefore && m.bootStopped(i, host.Process{PID: stop.QemuPID, Created: stop.QemuCreated})
	}

	var res *StartResult
	var launchedAt time.Time
	// marker: this boot's after-boot setup is owed (this call launched qemu, or adopts the qemu of a start that ended
	// before finishing it); its one-time parts then run as on a fresh boot. nil = an ordinary adopt.
	var marker *setupMarker
	var mode bootSetup
	var qemu host.Process
	earlyRestarted := false   // earlyGuestFixes restarted zygote during the boot
	var earlyMounted []string // the fixes earlyGuestFixes mounted during the boot
	// Own the window cover, watchdog and progress for exactly this round.
	bootRound := m.beginBootRound(i, inst.Engine, opt.bridgeBoot, prog)
	bootRound.keepWatch = rt.Process == engine.WindowsNextProcess
	defer bootRound.close()
	prog.bootExpect = m.bootProgressStore().Estimate(i)
	if opt.creating {
		prog.bootTick = bootReportInterval
	}
	// owed: errors from here on leave a boot whose setup the next start finishes
	owed := func(err error) error {
		if marker == nil {
			return err
		}
		if rt.Process == engine.DarwinNextProcess {
			return emuboot.WithAdvice(err, "启动可能仍在进行，请稍后用 status 核对，再运行 start 接管同一实例")
		}
		return emuboot.WithAdvice(err, emuboot.Advice(marker.Until(), time.Now()))
	}
	onQemu := func(q host.Process) {
		bootRound.watch(q)
		m.bootSetupStore().Observe(i, marker, q, mode == setupLaunched, window, readyClockMS)
	}
	// the data prefetch of the launch (dataprefetch.go) ends with this start, whichever way it ends
	endDataPrefetch := func() {}
	defer func() { endDataPrefetch() }()
	var nextIntent *nextServiceExpect
	var stock ksu.StockModules
	var work guestctl.WorkPlan
	attempt, err := emuboot.StartRounds(opt.bootTraceReason, shutdownExitWait, func(reason string) (emuboot.Attempt, error) {
		trace.EnterRound()
		nextIntent = nil
		res, launchedAt, marker, mode = &StartResult{}, time.Time{}, nil, setupAdopted
		var emulator, adopted *host.Process
		var bootReport *emuboot.PackagedBootReport
		var bootLock *host.FileLock
		var adoptedAt time.Time
		p, running, err := startFindQemu(m, i)
		if err != nil {
			return emuboot.Attempt{}, err
		}
		if running && opt.watchQemu == nil && m.guestShuttingDown(ctx, i) {
			var err error
			if p, running, err = m.waitShutdown(ctx, i, p, prog); err != nil {
				return emuboot.Attempt{}, err
			}
		}
		// A boot watch and a late verification after a timeout can only adopt
		// the observed qemu. An intervening shutdown must not launch another one.
		only := opt.watchQemu
		if only == nil && opt.bridgeBoot != nil {
			only = opt.bridgeBoot.confirmQemu
		}
		if only != nil && (!running || p.PID != only.PID || p.Created != only.Created) {
			return emuboot.Attempt{}, errs.WithBootResult(
				errs.Newf(errs.LaunchFailed, "实例 %d 的模拟器已不在运行", i).WithOutput(fmt.Sprintf("pid %d", only.PID)),
				errs.BootResultEmulatorExitedBeforeBoot)
		}
		// no switch between window and headless while it runs (StartOptions.Window); when that cannot be told, it is
		// adopted as it runs
		if running && opt.watchQemu == nil && rt.Window != engine.WindowNone {
			if windowed, known := m.qemuWindowedOf(i, p); known {
				if rt.Window == engine.WindowManager && opt.Window && !windowed {
					// The new engine's window is a separate program: it can be added to a
					// running headless instance, no restart needed.
					if _, ok := m.attachWindow(ctx, inst, p); opt.Game && !ok {
						return emuboot.Attempt{}, gameWindowError()
					}
				} else if err := emuwindow.AdoptionConflict(i, emuwindow.ModeRequest{Window: opt.Window, Headless: opt.Headless}, windowed); err != nil {
					return emuboot.Attempt{}, err
				}
			}
		}
		if running {
			trace.Event("launch", "skipped reason=adopted")
			m.Log.Infof("ModAVD 实例 %d 已在运行（pid %d）", i, p.PID)
			prog.emit("launch", fmt.Sprintf("实例 %d 已在运行（pid %d），不重新开机", i, p.PID), progressLaunch)
			adopted, adoptedAt = &p, time.Now()
			state := m.bootSetupStore().Adopt(i, p, bootRound.id, readyClockMS)
			nextIntent = (*nextServiceExpect)(state.Services)
			if state.Pending != nil {
				bootRound.published, marker, mode = state.Published, state.Pending, setupOwed
				windowed, known := m.qemuWindowedOf(i, p)
				bootRound.cover(known && windowed, p)
				if regularFile(marker.LogFile) {
					res.LogFile = marker.LogFile
				}
			}
			if res.LogFile == "" {
				// the output of the emulator that runs it, when it was started into <root>\logs (by modavd or AUTO-MAS)
				res.LogFile = openLogFile(m.Root.LogsDir(), inst.Name+"-", ".log")
			}
		} else {
			if newStop() {
				return emuboot.Attempt{}, errBootStopped
			}
			if rt.Process == engine.DarwinNextProcess {
				if err := m.nextVacant(i); err != nil {
					return emuboot.Attempt{}, err
				}
			}
			if opt.installerXStockRecovery && !m.installerXStockRecoveryReady(i) ||
				!opt.installerXStockRecovery && m.installerXPending(i) {
				return emuboot.Attempt{}, installerXRecoveryError(i, "false", errInstallerXUnsafe)
			}
			if opt.bridgeMarker {
				// the execution bridge (bridge.go): an instance about to be launched boots writable already, so the
				// install after the setup needs one cold boot fewer
				if err := writeBridgeMarker(m.Root, i); err != nil {
					m.Log.Warnf("实例 %d 没放上执行桥的开机标记: %v", i, err)
				}
			}
			// NextDisplay may only attach to a ready, leased boot. The Mac
			// launch itself always uses the existing headless setup.
			launchWindow := opt.Window && !opt.launchHeadless && rt.Window != engine.WindowNone
			if !launchWindow && rt.Window != engine.WindowNone {
				// No engine is running here, so a window record on disk is the last boot's. The
				// window program can finish the shutdown itself, without the manager's cleanup,
				// and a headless boot writes no new record: the boot poll would take the old one
				// for this round's close and cancel the start.
				m.removeWindowRecord(i)
			}
			if opt.launchHeadless {
				m.Log.Infof("ModAVD 实例 %d 开机后要装 arm64 执行桥（要冷启动一到两次）：准备阶段无头开机，装好后再带窗口开机", i)
			}
			if rt.Process == engine.DarwinNextProcess && opt.Window {
				if err := emuwindow.CheckNextDisplay(inst, false); err != nil {
					return emuboot.Attempt{}, err
				}
			}
			if rt.Process != engine.DarwinNextProcess {
				emudiag.WarnStaleScreenshotShm(m.Log, i, m.Root.Ports().Console(i))
			}
			prepare := trace.Begin("launch-prepare")
			plan, err := startPrepareLaunch(m, context.WithValue(ctx, launchAppKey{}, opt.prefetchPackage), inst, settings, launchWindow, opt.kernelSURamdisk)
			prepare.Finish(err)
			if err != nil {
				return emuboot.Attempt{}, err
			}
			// Retire the previous boot's markers only after disk and path checks.
			m.removeSetupMarker(i)
			m.readiness().Remove(i)
			if err := plan.addNextBridgeBootArgs(inst, opt.nextBridgeWanted, &settings); err != nil {
				return emuboot.Attempt{}, err
			}
			if opt.retrySnapshot != nil {
				res.bridgeSnapshot = opt.retrySnapshot
			} else if opt.bridgeMarker && opt.bridgeBoot != nil && regularFile(filepath.Join(inst.Dir, "system.img.qcow2")) {
				res.bridgeSnapshot = opt.bridgeBoot.prepareBackup(ctx)
			}
			if err := ctxErr(ctx); err != nil {
				return emuboot.Attempt{}, err
			}
			if newStop() {
				return emuboot.Attempt{}, errBootStopped
			}
			// From here until Android has booted no modavd process re-registers it with the private server: the
			// emulator registers itself at the end of its boot (status polls would otherwise wait 5 s and warn).
			if bootLock, err = m.lock(ctx, i, "boot", bootLockWait, "正在开机"); err != nil {
				return emuboot.Attempt{}, err
			}
			m.startDiagnosticArchive(i)
			// the data disk's start into the host's file cache while qemu starts (dataprefetch.go): not waited for
			endDataPrefetch()
			if !opt.skipWarmPrefetch(settings) {
				endDataPrefetch = m.startDataPrefetch(ctx, inst, settings)
			}
			// A private GPU frame channel belongs only to this paired cold boot.
			// A headless boot or later adopted window keeps the ordinary RGB path.
			if launchWindow && rt.Window == engine.WindowManager && plan.engine == engine.Next && framegen.WantsDepth(m.Root.InstanceMeta(i), m.Root.SDK()) {
				plan.presentPipe = hostlaunch.NewPresentPipePair(launcherExe(m.Root, engine.Next), emuwindow.Exe(m.Root))
				if plan.presentPipe != nil {
					defer plan.presentPipe.Close()
				}
			}
			spawn := trace.Begin("launch")
			p, err := m.startEmulator(ctx, i, plan, newStop, spawnBootProcess)
			spawn.Finish(err)
			if plan.presentPipe != nil {
				plan.presentPipe.CloseEngine()
			}
			if err != nil && (rt.Process != engine.DarwinNextProcess || p.PID == 0 || p.Created == 0) {
				bootLock.Unlock()
				return emuboot.Attempt{}, err
			}
			launchedAt = time.Now()
			trace.Launched(reason)
			emulator = &p
			res.Launched = true
			res.launcher = p
			modules.TranslatorLaunched(inst, translator)
			m.installerXService().NextLaunched(inst, installer)
			res.launchWindow = launchWindow
			mode = setupLaunched
			res.LogFile = plan.logPath
			bootReport = plan.bootReport
			nextIntent = plan.nextServices
			stock, work = plan.stock, plan.work
			if stock.Withheld {
				// Only this boot, which then does not look for what KernelSU would have set up.
				settings.NextKernelSU = "off"
			}
			stock.Restarted = opt.nextRestarted
			// written before qemu shows up (a cancel may come first): until then it names qemu by its parent
			// emulator.exe, and the deadline counts from the launch (qemu starts right after it; onQemu moves it to
			// qemu's own start). Before the overlay: the round is published first.
			marker = &setupMarker{EmulatorPID: p.PID, EmulatorCreated: p.Created, LogFile: plan.logPath,
				Orientation: inst.Orientation(), ValidUntil: launchedAt.Add(window).Unix(), AliveMS: readyClockMS(), Round: bootRound.id,
				NextServices: (*emuboot.ServiceExpectation)(nextIntent)}
			bootRound.published = m.writeSetupMarker(i, *marker) == nil
			if err != nil {
				// The launcher exists even when its lease transition failed.
				// Leave the launch ID and marker for verified adoption.
				bootLock.Unlock()
				return emuboot.Attempt{}, err
			}
			bootRound.cover(launchWindow, host.Process{})
			if launchWindow && rt.Window == engine.WindowManager && !root.CurrentPlatform().Linux() {
				// The engine is headless; the window is the manager's own program. Not waited
				// for: the boot goes on whether it starts or not (a failure is only a warning).
				m.startWindowProgram(ctx, inst, p, plan.presentPipe)
				if plan.presentPipe != nil {
					plan.presentPipe.Close()
				}
			}
			prog.emit("launch", fmt.Sprintf("实例 %d 的模拟器已拉起（pid %d），等安卓开机", i, p.PID), progressLaunch)
		}

		// Preserve the outer boot lock and the optional live USB probe during this wait.
		outcome, err := emuboot.WaitPinned(ctx, emuboot.WaitEffects{
			Observe: func(q host.Process, changed bool) error {
				if q.PID != 0 && q.Created != 0 {
					res.qemu = q
				}
				if changed && rt.Process == engine.DarwinNextProcess {
					_ = emuboot.BindNext(m.Root, i, q, "")
				}
				if changed && opt.bridgeRecovery {
					opt.bridgeBoot.keepCloseEvent(q)
				}
				// Apply only the normal post-boot priority here. Avoid topology scans
				// in the boot wait and let post-boot tuning retry any failure.
				if changed && mode == setupLaunched && rt.Process == engine.WindowsNextProcess &&
					hostsched.LaunchChild(res.launcher, q) {
					priority := trace.Begin("launch-priority")
					priority.Finish(host.SetAboveNormalPriority(q))
				}
				onQemu(q)
				// The Linux launcher owns the console. Only its QEMU child
				// publishes gRPC, and Fishtank must track that exact process.
				if changed && res.launchWindow && rt.Window == engine.WindowManager && root.CurrentPlatform().Linux() {
					if _, ok := m.startWindowProgram(ctx, inst, q); opt.Game && !ok {
						return gameWindowError()
					}
				}
				return nil
			},
			Watch: func(ctx context.Context, q host.Process, cancel context.CancelCauseFunc) {
				m.watchBootProcess(ctx, i, q, cancel, false)
			},
			Wait: func(waitCtx context.Context, observe func(host.Process), stopSeen *bool) (host.Process, error) {
				var early func() bool
				if spec, _ := engine.For(inst.Engine); mode == setupLaunched && m.initialized(i) && spec.Features.GuestLibPatches {
					early = func() bool {
						done, restarted, mounted := m.earlyGuestFixes(waitCtx, inst, settings, prog)
						earlyRestarted = earlyRestarted || restarted
						earlyMounted = append(earlyMounted, mounted...)
						return done
					}
				}
				wait := trace.Begin("wait-boot")
				q, err := m.waitBoot(waitCtx, i, timeout, emulator, adopted, res.LogFile, prog, observe, stopSeen, early, bootReport)
				wait.Finish(err)
				return q, err
			},
			AfterBoot: func(waitCtx context.Context, q host.Process) error {
				if rt.Process == engine.DarwinNextProcess {
					return emuboot.BindNext(m.Root, i, q, "")
				}
				if !nextCreateNeedsADB(opt, mode, inst, settings.NextKernelSU) {
					return nil
				}
				ready := trace.Begin("create-adb-ready")
				err := m.waitNextCreateADB(waitCtx, i, q, timeout-time.Since(launchedAt), onQemu)
				ready.Finish(err)
				return err
			},
			Closing: func(observed host.Process) bool { return m.bootWindowClosingFor(i, observed) },
			Stopped: newStop,
			Release: bootLock.Unlock,
		})
		outcome.Adopted, outcome.AdoptedAt, outcome.Pinned = adopted, adoptedAt, only != nil
		return outcome, err
	}, func(adopted host.Process) {
		m.Log.Infof("ModAVD 实例 %d 接管的模拟器（pid %d）没等安卓开机完成就退出了（多半是正在关机），重新开机",
			i, adopted.PID)
	})
	if err != nil {
		if !attempt.Waited || errors.Is(err, errGameWindow) {
			// The guest can continue booting. Keep its setup marker for adoption.
			return launchedResult(res), err
		}
		switch err {
		case errBootStopped:
			return launchedResult(res), errBootStopped
		case errBootClosing:
			m.removeSetupMarker(i)
			return launchedResult(res), errBootClosing
		default:
			if errs.CodeOf(err) == errs.Timeout {
				modules.TranslatorTimedOut(inst)
			}
			return launchedResult(res), m.startFailure(ctx, i, owed(err), string(StatusStarting))
		}
	}
	qemu = attempt.Process
	res.qemu = qemu
	if res.Launched {
		res.BootSeconds = time.Since(launchedAt).Seconds()
		if !opt.creating {
			// the estimate of the next boot waits (a new instance's first boots do the first-boot work: not counted)
			m.recordBootSeconds(i, res.BootSeconds)
		}
		prog.emitBootComplete(fmt.Sprintf("实例 %d 安卓已开机（%.1f 秒）", i, res.BootSeconds))
	} else {
		prog.emitBootComplete(fmt.Sprintf("实例 %d 安卓已开机", i))
	}

	// This context covers one boot. A bridge restart afterwards has its own
	// setup and keeps the caller's original context.
	startCtx := ctx
	ctx, cancelSetup := context.WithCancelCause(ctx)
	defer cancelSetup(nil)
	waitedQemu := qemu
	m.watchBootProcess(ctx, i, waitedQemu, cancelSetup, true)
	exited := func() error {
		m.removeSetupMarker(i)
		return errs.WithBootResult(
			errs.Newf(errs.LaunchFailed, "ModAVD 实例 %d 的模拟器在开机设置期间意外退出，没能识别原因", i).
				WithOutput(fmt.Sprintf("pid %d\n%s", qemu.PID, orText(logTail(res.LogFile, 8), m.Root.LogsDir()))),
			errs.BootResultEmulatorExitedDuringSetup)
	}
	setupStopped := func() error {
		if context.Cause(ctx) == errBootStopped || newStop() {
			return errBootStopped
		}
		if context.Cause(ctx) == errBootClosing || m.bootWindowClosingFor(i, qemu) {
			m.removeSetupMarker(i)
			return errBootClosing
		}
		if qemu.PID != 0 && !qemu.Alive() {
			return exited()
		}
		return nil
	}
	if stopped := setupStopped(); stopped != nil {
		return launchedResult(res), stopped
	}

	// The guest boot this start sets up (bootRecord, written once the setup is done). An adopted qemu whose record
	// names another boot_id has had its guest reboot on its own since a start (or the boot watch) set it up: that
	// boot is owed its setup like one whose start was interrupted, with a marker of its own.
	bootIdentity := trace.Begin("guest-boot-identity")
	identityCtx := ctx
	if mode == setupLaunched && rt.Process == engine.WindowsNextProcess {
		identityCtx = adb.WithSetupShell(ctx)
	}
	_, bootID, _ := m.guestBoot(identityCtx, i, true)
	if (rt.Process == engine.DarwinNextProcess || moduleSetup && inst.NextPlay()) && !isUUID(bootID) && ctx.Err() == nil {
		// A transport switch can briefly lose the first read. Retry
		// once, never substitute a saved ID for the live kernel.
		_, bootID, _ = m.guestBoot(identityCtx, i, true)
	}
	bootIdentity.End("returned")
	previous, _ := m.readBootRecord(i)
	// An edit to modavd.toml cannot change the ramdisk of a running QEMU.
	if moduleSetup && inst.NextPlay() && mode != setupLaunched && previous.Names(qemu) {
		if previous.NextRootOff {
			settings.NextKernelSU = "off"
		} else {
			settings.NextKernelSU = "on"
		}
	}
	var trackedServices *nextServiceBootRecord
	if moduleSetup && inst.NextPlay() {
		if err := ctxErr(ctx); err != nil {
			if stopped := setupStopped(); stopped != nil {
				return launchedResult(res), stopped
			}
			return launchedResult(res), m.startFailure(ctx, i, owed(err), unknownState)
		}
		tracked, err := m.trackNextServiceBoot(i, qemu, bootID, nextIntent)
		if err != nil {
			return launchedResult(res), m.startFailure(ctx, i, owed(err), unknownState)
		}
		trackedServices = tracked
		if trackedServices != nil {
			// This QEMU launched with KernelSU, irrespective of an edit
			// made since the original Start (including after a failed one).
			settings.NextKernelSU = "on"
			ctx = context.WithValue(ctx, nextServiceBootKey{}, trackedServices)
		}
	}
	rebooted := previous.GuestRebooted(qemu, bootID)
	if mode == setupAdopted && rebooted {
		m.Log.Infof("实例 %d 的客体在模拟器没退出时自己重启过（boot_id %s → %s），这次开机后的设置按没做处理", i,
			shortBootID(previous.BootID), shortBootID(bootID))
		mode = setupOwed
		windowed, known := m.qemuWindowedOf(i, qemu)
		marker = &setupMarker{QemuPID: qemu.PID, QemuCreated: qemu.Created, LogFile: res.LogFile,
			ValidUntil: time.Now().Add(SetupMarkerGrace).Unix(), AliveMS: readyClockMS(), Round: bootRound.id}
		bootRound.published = m.writeSetupMarker(i, *marker) == nil
		// the record of the boot before names this same qemu and is done: it is of another round, and is taken away
		// before the overlay is started anyway
		m.readiness().Remove(i)
		bootRound.cover(known && windowed, qemu)
	}

	// A boot this start sets up is "starting" for status until that is done (emuboot.go); an adopt that owes
	// nothing only checks, and the instance stays online.
	// A take-over that finds it has real work to do (the first-boot setup, installing the host input method) starts
	// the record at that point (progressor.needReady).
	begin := func() *readyTracker { return m.readiness().Begin(i, qemu, bootID, bootRound.id) }
	if mode != setupAdopted || !m.initialized(i) {
		if mode == setupAdopted {
			// A failed first setup can be resumed even when another launcher started QEMU.
			marker = &setupMarker{QemuPID: qemu.PID, QemuCreated: qemu.Created, LogFile: res.LogFile,
				Orientation: inst.Orientation(), ValidUntil: time.Now().Add(SetupMarkerGrace).Unix(), AliveMS: readyClockMS(), Round: bootRound.id}
			bootRound.published = m.writeSetupMarker(i, *marker) == nil
		}
		prog.ready = begin()
		if prog.ready != nil && mode == setupAdopted {
			// a take-over that has the first-boot setup to do: the boot screen, after the record (a launched or owed boot has it
			// since before)
			windowed, known := m.qemuWindowedOf(i, qemu)
			bootRound.cover(known && windowed, qemu)
		}
	} else {
		// A take-over that finds real work to do (first-boot setup, installing the input method) on a boot with a window
		// gets the boot screen too, started after its record (a mere check shows nothing).
		prog.lazyReady = func() *readyTracker {
			t := begin()
			if t != nil {
				windowed, known := m.qemuWindowedOf(i, qemu)
				bootRound.cover(known && windowed, qemu)
			}
			return t
		}
	}
	defer func() { prog.ready.Close() }()

	orientation := inst.Orientation()
	var owedUntil time.Time // the deadline the deferred-mount warning names
	if marker != nil {
		owedUntil = marker.Until()
		if marker.Orientation != "" {
			orientation = marker.Orientation
		}
	}
	// This QEMU already finished a boot setup. Android keeps both the user's
	// rotation and the app policy across a guest-only reboot. A title-bar
	// click may have changed them since launch.
	if mode == setupOwed && previous.Names(qemu) && marker.Orientation == "" {
		orientation = ""
	}
	if inst.Engine == engine.Next && mode == setupOwed && rebooted {
		mode = setupNextRebooted
	}
	// A reclaim boot does its own trim after the setup, so the automatic one is left out (autotrim.go).
	if opt.noAutoTrim {
		ctx = withoutAutoTrim(ctx)
	}
	setupTiming := trace.Begin("after-boot")
	setupCtx := context.WithValue(ctx, stockModulesKey{}, stock)
	setupCtx = context.WithValue(setupCtx, guestWorkKey{}, work)
	ab, err := m.afterBoot(setupCtx, inst, settings, mode, orientation, owedUntil, res.LogFile, opt.prefetchPackage, prog)
	switch {
	case err != nil:
		setupTiming.End("error")
	case ab.nextRestart:
		setupTiming.End("restart-requested")
	case ab.LinkerAliasUnknown:
		setupTiming.End("unconfirmed")
	default:
		setupTiming.End("returned")
	}
	if stopped := setupStopped(); stopped != nil {
		return launchedResult(res), stopped
	}
	if err != nil {
		return launchedResult(res), m.startFailure(ctx, i, owed(err), unknownState)
	}
	if ab.nextRestart {
		res.nextRestart = true
		res.translatorFallback = ab.translatorFallback
		res.bootTraceReason = ab.bootTraceReason
		prog.emit("ksu-restart", fmt.Sprintf("实例 %d：正在关机再开机以应用 KernelSU 更改", i), progressIme)
		return res, nil
	}
	if ab.LinkerAliasUnknown {
		// The linker64 alias mount was sent but not confirmed: the guest may have it. Reporting the instance as
		// ready would hide that, so this start ends as unknown; a retry checks again (a mount that is there reads
		// as mounted).
		return launchedResult(res), m.startFailure(ctx, i, errs.Newf(errs.Internal,
			"未能确认实例 %d 的应用兼容设置是否已生效", i).
			WithAdvice("请再启动一次该实例，重新核对设置"), unknownState)
	}
	if opt.nextBridgeAction != "" {
		trace.Run("next-bridge-action", func() { m.finishNextBridgeStart(ctx, inst, mode, bootID, opt, &settings, res) })
		if res.nextRestart {
			res.bootTraceReason = "execution-bridge-change"
			prog.emit("ksu-restart", fmt.Sprintf("实例 %d：正在关机再开机以应用 KernelSU 更改", i), progressIme)
			return res, nil
		}
	}
	trace.Run("next-bridge-lists", func() { m.setupNextBridgeLists(ctx, inst, &settings, mode, opt, bootID) })
	if mode != setupAdopted {
		modules.RecordTranslator(ctx, inst, translator)
		trace.Run("installer-record", func() { m.installerXService().RecordNext(ctx, inst, installer, mode == setupLaunched) })
	}
	res.FirstBoot = ab.FirstBoot
	res.ZygoteRestarted = ab.ZygoteRestarted || earlyRestarted
	// what this boot mounted, the early pass and the setup pass together, a name at most once (the pass that did not
	// mount a fix reports it as already mounted, not as mounted again)
	seenFix := map[string]bool{}
	for _, name := range append(earlyMounted, ab.GuestFixes...) {
		if !seenFix[name] {
			seenFix[name] = true
			res.GuestFixes = append(res.GuestFixes, name)
		}
	}
	res.LogcatFile = ab.LogcatFile
	res.HostIME = ab.HostIME

	// Revalidate this boot before any readiness is published.
	err = emuboot.Complete(waitedQemu, emuboot.Completion{
		Pending:            ab.SetupPending || ab.LanguagePending,
		StorageNotRequired: moduleSetup, StorageChecked: ab.SDCardChecked, StorageReady: ab.SDCardReady,
	}, emuboot.CompletionEffects{
		Find: func() (host.Process, bool, error) {
			now, found, failure := m.findQemu(i)
			if failure != nil {
				failure = owed(failure)
			}
			return now, found, failure
		},
		Gone: func(q host.Process) error {
			if newStop() {
				return errBootStopped
			}
			if opt.bridgeRecovery && (context.Cause(ctx) == errBootClosing || m.bootWindowClosingFor(i, q)) {
				return errBootClosing
			}
			return exited()
		},
		Pinned: func(q host.Process, identifiedNow bool) {
			qemu = q
			if identifiedNow {
				if opt.bridgeRecovery {
					opt.bridgeBoot.keepCloseEvent(q)
				}
				m.watchBootProcess(ctx, i, q, cancelSetup, true)
			}
		},
		RemoveMarker: func() { m.removeSetupMarker(i) },
		WaitStorage: func() bool {
			prog.readySDCard()
			return m.waitSDCard(ctx, i)
		},
		CheckStillRunning: setupStopped,
		StorageUnavailable: func() error {
			if err := ctxErr(ctx); err != nil {
				return m.startFailure(ctx, i, owed(err), unknownState)
			}
			m.Log.Warnf("实例 %d 开机后 /sdcard 在 %.0f 秒内一直写不进文件；先返回，稍后再写", i, sdcardMountWait.Seconds())
			return nil
		},
		VerifyServices: func() error {
			if rt.Process == engine.DarwinNextProcess {
				return m.readyMacNext(ctx, i, qemu, bootID)
			}
			if trackedServices != nil && trackedServices.Expect.Proxy {
				trackedServices.Verified = true
				if err := m.writeNextServiceBoot(i, *trackedServices); err != nil {
					return m.startFailure(ctx, i, owed(err), unknownState)
				}
			}
			return nil
		},
		PublishReady: func(qemu host.Process) {
			// A bridge task reports starting between its own boots, never online.
			opt.bridgeBoot.setUp()
			prog.ready.Finish()
			res.SetupPending = ab.SetupPending
			res.LanguagePending = ab.LanguagePending
			if bootID != "" {
				m.writeBootRecord(i, bootRecord{QemuPID: qemu.PID, QemuCreated: qemu.Created, BootID: bootID, NextRootOff: moduleSetup && inst.NextPlay() && settings.NextKernelSU == "off"})
			}
			if opt.watchQemu == nil && (!moduleSetup || rt.Process == engine.WindowsNextProcess) {
				m.startBootWatch(i, qemu, inst.Engine)
			}
		},
	})
	if err != nil {
		return launchedResult(res), err
	}
	// the setup is recorded as done: the boot screen gives the windows back within a look; not left to chance when this
	// start is about to return
	bootRound.confirm()

	// the first-boot setup changed mas-avd.json (initialized, launcher, renderer): build the result from disk again.
	// An ordinary start is complete at ready, so use its caller's context.
	// A bridge update still has to verify the guest. Keep the close watcher
	// active while instanceInfo reads the native bridge property.
	if opt.bridgeRecovery {
		startCtx = ctx
	}
	var display *host.Process
	if opt.display != nil && opt.Window {
		holder, err := m.openNextDisplay(startCtx, i, qemu, *opt.display, "Activate")
		if err != nil {
			return launchedResult(res), err
		}
		// This authenticated Active receipt is the result of this operation.
		// A second Status query cannot make the grant more authoritative.
		display = &holder
		res.launchWindow = res.Launched
	}
	res.Instance = m.instanceInfoAfterStart(startCtx, inst, &qemu, display)
	if opt.Game {
		if isUUID(bootID) {
			res.gameBootID = bootID
		}
		if display != nil {
			res.gameWindowReady = true
		} else {
			// Recheck the recorded Fishtank against this exact QEMU after setup.
			_, res.gameWindowReady = m.windowProgramOf(i, &qemu)
		}
	}
	res.TotalSeconds = time.Since(t0).Seconds()
	res.qemu = qemu
	if opt.bridgeRecovery {
		if stopped := setupStopped(); stopped != nil {
			return launchedResult(res), stopped
		}
	} else if newStop() {
		return launchedResult(res), errBootStopped
	}
	prog.emit("done", fmt.Sprintf("实例 %d 已就绪（共 %.1f 秒）", i, res.TotalSeconds), progressTotal)
	return res, nil
}

// launchedResult is res when this call launched the emulator, nil otherwise. Only a call that launched a boot may
// hand its identity to a caller that shuts it down later; an adopt names a boot someone else started.
func launchedResult(res *StartResult) *StartResult {
	if res != nil && res.Launched {
		return res
	}
	return nil
}

func GameSessionsSupported() bool { return game.Supported(configuredNextDisplay() != nil) }

// Keep the ordinary start and install locks scoped to their own operations.
// Two play requests must not race to foreground different apps on one guest.
// After presentation the optional watcher is read-only.
func (m *Manager) startGame(ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
	lock, ok, err := m.tryOperationLock(i, "game")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.Newf(errs.Busy, "实例 %d 正在启动另一个游戏", i)
	}
	release := sync.OnceFunc(lock.Unlock)
	defer release()

	res, err := m.bootAndCount(ctx, i, opt)
	if err != nil || res == nil {
		return res, err
	}
	if !res.gameWindowReady {
		return res, gameWindowError()
	}
	q := res.qemu
	if q.PID == 0 || q.Created == 0 || !q.Alive() || !isUUID(res.gameBootID) {
		return nil, errs.Newf(errs.LaunchFailed, "无法确认实例 %d 仍是这次启动的模拟器", i)
	}
	guest := appGuestOf(m, i)
	g := game.Session{BootID: res.gameBootID, Alive: q.Alive, Shell: guest.Shell}
	res.App, res.Game = g.Present(ctx, *opt.Launch, func(ctx context.Context, shell game.Shell) *AppLaunch {
		guest.Shell = shell
		launcher := m.appLauncher()
		launcher.GuestOf = func(int) appGuest { return guest }
		return launcher.OpenApp(ctx, i, *opt.Launch)
	})
	if res.App.OK {
		release()
		if opt.WaitGame && res.Game.End == "" {
			res.Game.End = g.WaitExit(ctx, *opt.Launch)
		}
	}
	return res, nil
}
