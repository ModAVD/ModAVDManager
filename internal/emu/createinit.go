package emu

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/ksu"
	"modavd/internal/emu/provision"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

// A new instance is set up before create returns (10-30): one headless boot that runs the per-boot setup, the host
// IME, the first-boot setup (bootsetup/initialize.go) and the bridge install with its cold boots (bridge.go; skipped with
// --no-bridge), then a normal shutdown (sync first) and a wait until qemu is gone. Its first start afterwards is as
// fast as any other. Until the setup is done the instance is "creating": status / list / info say so; start, set,
// bridge, delete and create on its index are refused as busy. A setup that fails leaves it "create_failed" with the
// reason and that boot's log; `create --resume <i>` runs the setup again (shutting down normally an emulator the
// failed one left running), delete removes it. Instances created
// before 0.2.0 have no creation state and keep doing that setup on their first start.
//
// State: instances.<i>.creationState ("creating" / "failed"), creationError, creationLog in mas-avd.json (removed
// once the setup is done; "creating" is written together with the instance's other keys, before it is listed), and
// the lock .mas_<i>.create.lock, held for the whole setup. "creating" without anybody holding that lock is a create
// that was killed half way: it reads as failed. While it runs, the setup's percentage (createProgress, by the steps
// done) is in .mas_<i>.create.progress, which status / list read as creation_progress.
// An explicit stop cancellation uses .mas_<i>.create.cancel to notify the creator across processes (createcancel.go).

const (
	creationCreating = provision.Creating
	creationFailed   = provision.Failed

	// DefaultCreateTimeout bounds create's whole setup (create --timeout): three boots, the bridge script, a shutdown.
	DefaultCreateTimeout = provision.DefaultCreateTimeout
	// createStopTimeout bounds the shutdown at the end of the setup, also after the setup's own deadline passed.
	createStopTimeout = provision.SetupStopTimeout

	interruptedCreation = provision.Interrupted
)

// Hooks for the tests (a setup without an emulator).
var (
	createStart   = (*Manager).Start
	createStop    = (*Manager).stopAndWait
	createCheck   = (*Manager).checkCreated
	createRunning = func(m *Manager, i int) (bool, error) { _, ok, err := m.findQemu(i); return ok, err }
	// createLaunchGoneWait bounds how long a shutdown waits for a launched emulator's qemu to register or the
	// launcher to exit (stopAndWait).
	createLaunchGoneWait = 30 * time.Second
)

// setupNew binds the guest and current instance to one provisioning transaction.
func (m *Manager) setupNew(ctx context.Context, i int, cfg *avd.Ini, req CreateRequest, lock *host.FileLock) (info *InstanceInfo, retErr error) {
	defer func() {
		lock.Unlock()
		// The setup's own stops never retire adb between boots. Only
		// recheck after the final shutdown and release of the slot.
		if retErr == nil {
			m.cleanupIdleAdb(ctx, adbCleanupTimeout)
		}
	}()
	defer func() {
		if retErr != nil {
			retErr = m.withCreateErrorState(i, retErr, true)
		}
	}()
	var sr *StartResult
	var verified bool
	returnInfo := func(ctx context.Context) error {
		var err error
		info, err = m.Info(ctx, i)
		return err
	}
	setup := provision.Setup{Attempt: m.creationAttempt(), Progress: m.createProgressStore(), Log: m.Log}
	retErr = setup.Run(ctx, provision.SetupRequest{
		Index: i, Resume: req.Resume, Timeout: req.Timeout, Progress: req.Progress, LogToInstance: req.LogToInstance,
	}, provision.SetupEffects{
		Plan: func() provision.SetupPlan {
			plan := provision.SetupPlan{Bridge: m.bridgeWanted(i, cfg), Initialized: m.initialized(i)}
			plan.Engine, _ = instanceEngine(m.Root, i)
			if plan.Engine.Runtime().Setup == engine.SetupModules {
				plan.NextPlay = (&avd.Instance{Config: cfg, Engine: plan.Engine}).NextPlay()
				if plan.NextPlay {
					settings, _ := instsettings.Load(avd.Dir(m.Root, i), os.Getenv)
					plan.ExtendedNextSetup = settings.NextKernelSU != "off"
					if in, err := m.instance(i); err == nil {
						plan.SingleBoot = m.createSingleBoot(in, settings)
					}
				}
			}
			return plan
		},
		StopLeftover: func(ctx context.Context) error { return m.stopCreateLeftover(ctx, i) },
		Boot: func(ctx context.Context, noBridge bool, timeout time.Duration, progress func(Progress)) (string, error) {
			var err error
			sr, err = createStart(m, ctx, i, StartOptions{creating: true, NoBridge: noBridge, Timeout: timeout, Progress: progress})
			if sr == nil {
				return "", err
			}
			return sr.LogFile, err
		},
		Verify: func(ctx context.Context, bridge bool) error {
			err := createCheck(m, ctx, i, bridge, sr)
			verified = err == nil
			if err == nil && bridge && sr.Launched && root.CurrentPlatform().Windows() {
				m.trimAfterBridge(ctx, i)
			}
			return err
		},
		Stop: func(ctx context.Context) error {
			if err := createStop(m, context.WithValue(ctx, stopOriginKey{}, "create-final"), i); err != nil {
				return err
			}
			// The create lock still excludes other starts. If preparation fails,
			// the original remains usable and a later move can repair it at boot.
			if verified && engine.Next.Runtime().Setup == engine.SetupModules {
				if in, err := m.instance(i); err == nil && in.NextPlay() {
					spec, _ := engine.For(engine.Next)
					if err := m.prepareNextKeyDisk(ctx, in, spec, true); err != nil {
						m.Log.Warnf("实例 %d 没能预先改用相对磁盘路径：%v", i, err)
						if errs.OutputOf(err) != "" {
							m.Log.Infof("%s", errs.LogText(err))
						}
					}
				}
			}
			return nil
		},
		KeepRunningOnError: installerXNeedsRecovery,
		CurrentBootLog: func() string {
			if marker, ok := m.readSetupMarker(i); ok {
				return marker.LogFile
			}
			return ""
		},
		NewestLog: func(since time.Time) string { return m.newestEmulatorLog(i, since) },
		Complete:  returnInfo,
	})
	if retErr != nil {
		return nil, retErr
	}
	return info, nil
}

// trimAfterBridge is optional. Keep the shutdown budget and finishCreation's
// lock wait out of the time the discard probe and idle-maint request can use.
func (m *Manager) trimAfterBridge(ctx context.Context, i int) {
	deadline, ok := ctx.Deadline()
	until := deadline.Add(-createStopTimeout - stopLockWait)
	now := time.Now()
	if !ok || !until.After(now) {
		return
	}
	if limit := now.Add(autoTrimTimeout); limit.Before(until) {
		until = limit
	}
	trimCtx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	m.tryAutoTrim(trimCtx, i, true)
}

// stopCreateLeftover ends the failed attempt's qemu before a resume boots again.
// The create watcher must not cancel this shutdown or trigger a second cleanup
// try. Use the caller's context, as before, rather than the watched setup context.
func (m *Manager) stopCreateLeftover(ctx context.Context, i int) error {
	lock, err := m.lockBridgeOperation(i)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	if err := m.overlayPendingError(i); err != nil {
		return err
	}
	running, err := createRunning(m, i)
	if err != nil {
		e := errs.As(err)
		return errs.Wrap(e.Code, err, e.Message).WithAdvice(e.Advice)
	}
	if !running {
		return nil
	}
	m.Log.Infof("实例 %d 上次新建时开的模拟器还开着，先正常关机再重新初始化", i)
	sctx, cancel := context.WithTimeout(ctx, createStopTimeout)
	defer cancel()
	if err := createStop(m, context.WithValue(sctx, stopOriginKey{}, "create-leftover"), i); err != nil {
		e := errs.As(err)
		return errs.WrapCause(e.Code, err, "实例 %d 上次新建后未能正常关机：%s", i).
			WithAdvice("请先正常关闭该实例，再继续新建")
	}
	return nil
}

// checkCreated: what the setup's boot was for is all there, read from the running guest before it shuts down.
func (m *Manager) checkCreated(ctx context.Context, i int, bridge bool, sr *StartResult) error {
	if k, _ := instanceEngine(m.Root, i); k == engine.Next {
		// Only the first-boot record is required. The host IME is optional
		// and the user may have chosen a different default.
		if meta := m.Root.InstanceMeta(i); meta == nil || !metaTruthy(meta.Get("initialized")) {
			return errs.New(errs.NotReady, "没做完：首次初始化")
		}
		return nil
	}
	var missing, output []string
	if root.CurrentPlatform().Windows() {
		if _, err := m.readRegional(i); err != nil {
			missing = append(missing, "语言和时区设置")
			output = append(output, errs.LogText(err))
		}
	}
	if meta := m.Root.InstanceMeta(i); meta == nil || !metaTruthy(meta.Get("initialized")) {
		missing = append(missing, "首次初始化")
	}
	if !sr.HostIME {
		channel, _ := m.hostImeChannel(true, sr.LogFile)
		if root.CurrentPlatform().Windows() || channel {
			missing = append(missing, "宿主输入法")
		}
	}
	if bridge && m.guestBridgeWithin(ctx, i, statusAdbTimeout) != bridgeProp {
		missing = append(missing, "应用兼容性设置")
		output = append(output, fmt.Sprintf("logs/modavd-bridge-%d-*.log", i))
	}
	if len(missing) > 0 {
		msg := "没做完：" + strings.Join(missing, "、")
		output = append(output, sr.Warnings...)
		return errs.New(errs.NotReady, msg).WithOutput(strings.Join(output, "\n"))
	}
	return nil
}

// stopAndWait shuts instance i down normally (sync first; Stop's own fallbacks) and waits for its qemu to exit.
func (m *Manager) stopAndWait(ctx context.Context, i int) error {
	running, err := createRunning(m, i)
	if err != nil {
		return err
	}
	if !running {
		if running, err = m.waitLaunchRegistration(ctx, i); err != nil {
			return err
		}
		if !running {
			if engine.Next.Runtime().Process == engine.DarwinNextProcess && m.nextLeasePresent(i) {
				return m.nextVacant(i)
			}
			return nil
		}
	}
	if _, err := m.Stop(ctx, i, StopOptions{creating: true, traceOrigin: stopOriginFrom(ctx)}); err != nil {
		return err
	}
	return m.waitQemuGone(ctx, i)
}

// waitLaunchRegistration: no qemu is registered. When this round's setup marker names a launched emulator.exe, its
// qemu may still register (the new engine is claimed only after it writes its registration), so wait for that or for
// the launcher to exit, within createLaunchGoneWait. registered=true when qemu showed up meanwhile. Neither
// confirmed: the shutdown state is unknown, and saying "already shut down" would be a lie. Never claims a qemu by
// process name.
func (m *Manager) waitLaunchRegistration(ctx context.Context, i int) (registered bool, err error) {
	mk, ok := m.readSetupMarker(i)
	if !ok || mk.EmulatorPID == 0 {
		return false, nil
	}
	launcher := host.Process{PID: mk.EmulatorPID, Created: mk.EmulatorCreated}
	deadline := time.Now().Add(createLaunchGoneWait)
	for {
		running, err := createRunning(m, i)
		if err != nil {
			return false, err
		}
		if running {
			return true, nil
		}
		if !launcher.Alive() {
			return false, nil
		}
		if time.Now().After(deadline) {
			return false, errs.Newf(errs.Timeout,
				"实例 %d 的模拟器仍在启动，关机状态不确定", i).WithOutput(fmt.Sprintf("pid %d", mk.EmulatorPID)).
				WithAdvice(fmt.Sprintf("稍后用 modavd stop %d 确认", i))
		}
		select {
		case <-ctx.Done():
			return false, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		case <-time.After(time.Second):
		}
	}
}

// createSingleBoot: create does not restart the instance to activate the modules it has just staged. Its first-boot
// setup needs root, which works as soon as ksud is in place, but none of the modules: create shuts the instance down
// anyway, and the first start activates them. The restart stays where create has to see a module work: Digitalis pinned
// in modavd.toml either runs or fails the create, and so does the app proxy.
func (m *Manager) createSingleBoot(in *avd.Instance, s instsettings.Settings) bool {
	if !ksu.WindowsTranslator(in) || in.NextBridge != "" || s.NextKernelSU == "off" || s.NextControl == "off" ||
		ksu.TranslatorSetting(s) == "digitalis" ||
		avd.DataEncryptionMeta(m.Root.InstanceMeta(in.Index)) != avd.DataEncryptionNone {
		return false
	}
	services, err := m.readNextServices(in.Index)
	return err == nil && len(services.proxy) == 0
}

// createGoesOn: this is a create's boot that can finish the setup without the restart it would ask for. The restart is
// still right when Digitalis or InstallerX is not staged, since the boot after it tries again, and when su does not
// work, since the rest of the setup runs commands as root. When this start has restarted already, the modules should
// be active: asking again makes the create fail (Start) instead of leaving that to the first start.
func (m *Manager) createGoesOn(ctx context.Context, in *avd.Instance, mode bootSetup, s instsettings.Settings) bool {
	if mode != setupLaunched || !m.creationAttempt().IsCreating(in.Index) || !m.createSingleBoot(in, s) {
		return false
	}
	if plan := translatorPlanOf(ctx); plan != nil && plan.Restarted {
		return false
	}
	for _, reason := range []string{LastTranslatorStatus(in.Dir).Reason, LastInstallerStatus(in.Dir).Reason} {
		if reason == "install_failed" || reason == "unconfirmed" {
			return false
		}
	}
	return m.shell(ctx, in.Index, "su 0 true", 0).Code == 0
}

func (m *Manager) createProgressStore() provision.ProgressStore {
	return provision.ProgressStore{Root: m.Root, Log: m.Log, WriteAtomic: writeFileReplace}
}

func (m *Manager) createProgressPath(i int) string        { return m.createProgressStore().Path(i) }
func (m *Manager) writeCreateProgress(i int, ev Progress) { m.createProgressStore().Write(i, ev) }
func (m *Manager) removeCreateProgress(i int)             { m.createProgressStore().Remove(i) }
func (m *Manager) createPercent(i int) (int, CreateETA)   { return m.createProgressStore().Read(i) }

// nextCreateNeedsADB limits the first-boot probe to fresh rooted Play
// create launches, not normal starts, adoption or the post-install reboot.
func nextCreateNeedsADB(opt StartOptions, mode bootSetup, inst *avd.Instance, kernelSU string) bool {
	return opt.creating && !opt.nextRestarted && mode == setupLaunched && inst.Engine.Runtime().Setup == engine.SetupModules && inst.NextPlay() && kernelSU != "off"
}

// Keep the instance boot lock and pinned QEMU in Manager during the readiness hint.
func (m *Manager) waitNextCreateADB(parent context.Context, i int, q host.Process, remaining time.Duration, heartbeat func(host.Process)) error {
	serial := m.Root.Ports().Serial(i)
	return emuboot.WaitUSB(parent, emuboot.USBRequest{
		Index: i, Serial: serial, Budget: emuboot.USBBudget(remaining, statusAdbTimeout, adbAfterBootWait), Poll: bootPollInterval, RegisterEvery: bootRegisterEvery,
	}, emuboot.USBBackend{
		CheckProcess: func() error {
			if context.Cause(parent) == errBootStopped || m.bootStopped(i, q) {
				return errBootStopped
			}
			if q.PID == 0 || q.Created == 0 || !q.Alive() {
				return errs.WithBootResult(
					errs.Newf(errs.LaunchFailed, "实例 %d 的模拟器已不在运行", i).WithOutput(fmt.Sprintf("pid %d", q.PID)),
					errs.BootResultEmulatorExitedBeforeBoot)
			}
			return nil
		},
		Heartbeat: func() {
			if heartbeat != nil {
				heartbeat(q)
			}
		},
		Probe: func(ctx context.Context) adb.Result {
			return m.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: statusAdbTimeout, TotalTimeout: true}, "shell", emuboot.USBProbe)
		},
		Register: func(ctx context.Context) bool { return registerBooted(ctx, m, i) },
		OnTimeout: func() {
			m.Log.Warnf("实例 %d 已开机，但等待初始化前的私有 adb 连接稳定超时；继续正常初始化", i)
		},
	})
}
