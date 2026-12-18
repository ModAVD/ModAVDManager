package emu

import (
	"context"
	"fmt"
	emuwindow "modavd/internal/emu/window"

	"modavd/internal/avd"
	emubridge "modavd/internal/emu/bridge"
	"modavd/internal/emu/contract"
	emuoverlay "modavd/internal/emu/overlay"
	"modavd/internal/errs"
	"modavd/internal/host"
)

const (
	bridgeTaskLock = emubridge.TaskLock
	bridgeBootLock = emubridge.RestartLock
)

type bridgeBootContextKey struct{}
type bridgeBootState = contract.BridgeBootState

// The Manager retains the overlay and rollback references shared with Start and
// bridge recovery. Only emubridge.Task publishes status or takes the restart lock.
type bridgeBoot struct {
	m *Manager
	i int
	*emubridge.Task
	overlay      *overlayHandle
	backupLock   *host.FileLock
	confirmQemu  *host.Process
	releaseClose func()
}

func (m *Manager) bridgeBootStore() emubridge.BootStore {
	return emubridge.BootStore{Root: m.Root, Log: m.Log, WriteAtomic: writeFileReplace,
		TaskHeld: func(i int) bool { return m.lockHeld(i, bridgeTaskLock) }}
}

func (m *Manager) newBridgeBoot(i int, state bridgeBootState, forward func(Progress)) *bridgeBoot {
	job := emubridge.NewTask(i, m.bridgeBootStore(), state, forward,
		func() (*host.FileLock, bool, error) { return m.tryOperationLock(i, bridgeBootLock) },
		func() (bool, error) { _, running, err := m.qemuOf(i); return running, err })
	return &bridgeBoot{m: m, i: i, Task: job}
}

func (m *Manager) bridgeBootPath(i int) string                  { return m.bridgeBootStore().Path(i) }
func (m *Manager) readBridgeBoot(i int) (bridgeBootState, bool) { return m.bridgeBootStore().Read(i) }
func (m *Manager) clearBridgeBoot(i int)                        { m.bridgeBootStore().Clear(i) }

// A create, a boot watch, and the task's child boots do not take a second task lock.
func ownsBridgeTask(opt StartOptions) bool {
	return opt.bridgeBoot == nil && opt.watchQemu == nil && !opt.bridgeLocked && !opt.creating
}

func (b *bridgeBoot) restart() error {
	if b == nil {
		return nil
	}
	return b.Task.Restart()
}

func (b *bridgeBoot) setUp() {
	if b != nil {
		b.Task.SetUp()
	}
}

// A verification boot belongs to this task even after it publishes ready.
// Keep its process-specific close signal alive until verification finishes.
func (b *bridgeBoot) keepCloseEvent(q host.Process) {
	if b == nil {
		return
	}
	release := emuwindow.RetainBootCloseEvent(q)
	if b.releaseClose != nil {
		b.releaseClose()
	}
	b.releaseClose = release
}

// finish ends the task (the start that owns it returns res, err): the boot screen gives the windows back now, and a
// stop is no longer busy.
func (b *bridgeBoot) finish(res *StartResult, err error) {
	if b.releaseClose != nil {
		b.releaseClose()
	}
	if b.backupLock != nil {
		b.m.discardUnusedBridgeBackup(b.i)
		b.backupLock.Unlock()
	}
	b.m.clearBridgeBoot(b.i)
	defer func() {
		b.overlay.Release()
		b.Task.ReleaseRestart()
	}()
	if err == nil && res != nil {
		b.overlay.Confirm(emuoverlay.ConfirmWait)
		b.Task.Complete(res.TotalSeconds)
	}
}

func startBridgeWanted(inst *avd.Instance, opt StartOptions) bool {
	return opt.watchQemu == nil && !opt.NoBridge && bridgeGuestSupported(inst.Config) &&
		bridgeEnabled(inst.Engine, inst.BridgeDisabled)
}

// startBooted sets up the boot, including launch prefetch, without opening the app.
// bridgePrepLaunch: a launch of this start (opt; bridge: Start wants the execution bridge; marker: its boot marker is
// there already) is headless although the caller asked for a window, because the bridge is surely installed after it,
// with a cold boot or two: the marker is not there yet (the instance never had the bridge: this launch places it), or
// the caller knows (bridgePrep). With the marker there, whether the guest has the bridge is only known once it runs,
// so that launch has the window as asked.
func bridgePrepLaunch(opt StartOptions, bridge, marker bool) bool {
	return bridge && opt.Window && (opt.bridgePrep || !marker)
}

// afterStartBridge is the end of Start (res: its boot, set up): the execution bridge's install or update, and the
// last boot with the window asked for when the instance runs headless after them.
func (m *Manager) afterStartBridge(ctx context.Context, i int, opt StartOptions, bridge bool,
	res *StartResult) (*StartResult, error) {
	var err error
	switch {
	// The execution bridge (bridge.go): its marker is there and the guest still runs the stock translator. After the
	// whole setup, because installing takes a cold boot or two; and only on a boot this start launched, never on a
	// running instance it adopted (someone may be playing on it: the install restarts adbd and boots it cold).
	case bridge && res.Launched && m.bridgePending(ctx, i):
		span := bootTiming(ctx).Begin("execution-bridge-install")
		if opt.bridgeLocked {
			res, err = m.installBridge(ctx, i, opt, res, bridgeInstallRounds)
		} else {
			res, err = m.finishBridge(ctx, i, opt, res)
		}
		span.Finish(err)
	// The bridge is installed: its files are updated when they are not this package's payload (the package was updated
	// since), also only on a boot this start launched. `modavd bridge <i> install` (bridgeLocked) updates by itself.
	case bridge && res.Launched && !opt.bridgeLocked:
		span := bootTiming(ctx).Begin("execution-bridge-check")
		res, err = m.updateBridge(ctx, i, opt, res)
		span.Finish(err)
	}
	if err != nil || res == nil {
		return res, err
	}
	// Asked for the window, and the instance runs headless after the prep boots (or after a prep launch with nothing
	// to install after all): one more cold boot, after a normal shutdown, gives it the window. A running instance
	// does not switch (StartOptions.Window), so this is never an adopt.
	if opt.Window && res.Launched && !res.launchWindow {
		if !opt.bridgeLocked {
			lock, err := m.lockBridgeOperation(i)
			if err != nil {
				return res, err
			}
			defer lock.Unlock()
		}
		m.Log.Infof("ModAVD 实例 %d 准备阶段无头开机已做完，关机后按要求带窗口开机", i)
		if err := opt.bridgeBoot.restart(); err != nil {
			return nil, err
		}
		r, err := m.bridgeRestart(ctx, i, StartOptions{Window: true, Timeout: opt.Timeout, Progress: opt.Progress,
			creating: opt.creating, bridgeBoot: opt.bridgeBoot, prefetchPackage: opt.prefetchPackage})
		if err != nil {
			return nil, errs.Wrap(errs.As(err).Code, err, fmt.Sprintf("实例 %d 准备完以后带窗口开机失败: %v", i, err))
		}
		r.Warnings = append(append([]string{}, res.Warnings...), r.Warnings...)
		// The orchestration owns the bridge lock. Retry on this fresh boot if the headless rounds left the
		// bridge pending. A successful install may need one more windowed cold boot to load the payload.
		if bridge && r.Launched && m.bridgePending(ctx, i) {
			r, err = m.installBridge(ctx, i, opt, r, 1)
			if err != nil {
				return r, err
			}
		}
		res = r
	}
	return res, nil
}
