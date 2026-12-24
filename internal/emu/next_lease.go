package emu

import (
	"context"
	"errors"
	"os"
	"time"

	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/shutdown"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// Keep raw AVD lookup available to diagnostics. Only a Manager operation
// needs the host's engine and target-image policy.
func (m *Manager) macNextInstance(i int) (*avd.Instance, error) {
	in, err := avd.Get(m.Root, i)
	if err != nil {
		return nil, err
	}
	if _, err := strictEngine(in); err != nil {
		return nil, err
	}
	if !in.VisibleOnHost() {
		return nil, errs.New(errs.Unsupported, avd.NextOnlyAdvice())
	}
	return in, nil
}

func macNextConfig(in *avd.Instance) bool {
	return in != nil && in.Config != nil && in.VisibleOnHost() && in.Config.Value("abi.type") == "arm64-v8a" &&
		in.Config.Value("hw.cpu.arch") == "arm64" && in.Config.Value("tag.id") == "google_apis_playstore"
}

func (m *Manager) nextLeasePresent(i int) bool {
	_, err := os.Lstat(m.Root.NextLeasePath(i))
	return !errors.Is(err, os.ErrNotExist)
}

// Start has already dropped its stop lock. Creation cleanup can race with
// stop --cancel-create too. Never wait here: Stop may be waiting for Start.
// Keep the stop lock through retirement, always before the lease lock.
func (m *Manager) nextVacant(i int) error {
	stop, ok, err := m.tryOperationLock(i, "stop")
	if err != nil {
		return err
	}
	if !ok {
		return emuboot.NextLeaseBusy(i)
	}
	defer stop.Unlock()
	return emuboot.NextVacantUnderStop(m.Root, i)
}

func (m *Manager) admitMacNext(ctx context.Context, l root.NextLease, exe string) error {
	if err := emuboot.CheckNextLaunch(m.Root, l, exe); err != nil {
		return err
	}
	for _, ensure := range []func(context.Context, time.Duration) (bool, error){m.ADB.EnsureServer, m.ADB.EnsureScriptServer} {
		up, err := ensure(ctx, adbServerStartTimeout)
		if err != nil {
			return err
		}
		if !up {
			return errs.New(errs.NotReady, "工作区私有 adb 服务尚未就绪")
		}
	}
	return nil
}

func (m *Manager) readyMacNext(ctx context.Context, i int, q host.Process, bootID string) error {
	if !contract.IsBootID(bootID) {
		return emuboot.NextLeaseBusy(i)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	session, err := m.ADB.NextSession(ctx, i, q)
	if err != nil {
		return err
	}
	for {
		id, err := session.GuestID(ctx)
		if err == nil && id == bootID && session.Ready(ctx, id) {
			return emuboot.BindNext(m.Root, i, q, id)
		}
		if !sleepOrDone(ctx, 250*time.Millisecond) {
			return emuboot.NextLeaseBusy(i)
		}
	}
}

func (m *Manager) stopMacNext(ctx context.Context, i int, q host.Process, force bool, deadline time.Time) (string, bool, error) {
	if force {
		return "", false, errs.New(errs.Unsupported, "macOS Next 只允许核验身份并同步数据后正常关机")
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	r := m.Root
	l, err := r.ReadNextLease(i)
	if err != nil {
		return "", false, emuboot.NextLeaseBusy(i)
	}
	if l.QEMU.PID == 0 {
		if err := emuboot.BindNext(r, i, q, ""); err != nil {
			return "", false, err
		}
	}
	lock, err := emuboot.LockNextLease(r, i)
	if err != nil {
		return "", false, err
	}
	defer lock.Unlock()
	pinned, err := r.ReadNextLease(i)
	if err != nil || l.LaunchID != pinned.LaunchID || pinned.QEMU != emuboot.NextProcess(q) {
		return "", false, emuboot.NextLeaseBusy(i)
	}
	session, err := m.ADB.NextSession(ctx, i, q)
	if err != nil {
		return "", false, err
	}
	m.revokeNextDisplay(ctx, pinned)
	synced, err := shutdown.DrainNext(ctx, i, session, pinned.BootID, func(id string) error {
		now, err := r.ReadNextLease(i)
		if err != nil || now != pinned {
			return emuboot.NextLeaseBusy(i)
		}
		pinned.BootID, pinned.Phase = id, "draining"
		return r.WriteNextLease(pinned)
	})
	if err != nil {
		return "", synced, err
	}
	// Stop keeps the operation lock while waiting. The draining lease blocks
	// spawn and bind, and only the stop lock owner can retire the lease.
	lock.Unlock()
	return m.waitNextExit(ctx, pinned)
}

func (m *Manager) waitNextExit(ctx context.Context, pinned root.NextLease) (string, bool, error) {
	r, i := m.Root, pinned.Instance
	for !emuboot.NextReleased(r, pinned) {
		if !sleepOrDone(ctx, 150*time.Millisecond) {
			return "", true, errs.Newf(errs.Timeout, "实例 %d 的 QEMU、启动器、运行记录、锁或端口尚未全部释放，已保留启动租约", i)
		}
	}
	final, err := emuboot.LockNextLease(r, i)
	if err != nil {
		return "", true, err
	}
	defer final.Unlock()
	if now, err := r.ReadNextLease(i); err != nil || now != pinned || !emuboot.NextReleased(r, pinned) {
		return "", true, emuboot.NextLeaseBusy(i)
	}
	m.retireExitedDisplay(ctx, pinned)
	if err := r.ReleaseNextLease(i); err != nil {
		return "", true, err
	}
	return "emu_kill", true, nil
}
