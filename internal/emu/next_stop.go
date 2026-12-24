package emu

import (
	"context"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

type nextGuest interface {
	GuestID(context.Context) (string, error)
	Sync(context.Context) error
	EmuKill(context.Context) error
}

// No fallback to a host signal, including for a launcher still holding
// the AVD lock. A console deadline is inconclusive until the exit check.
func drainNext(ctx context.Context, i int, s nextGuest, expected string, commit func(string) error) (bool, error) {
	id, err := s.GuestID(ctx)
	if err != nil || !contract.IsBootID(id) || expected != "" && expected != id {
		return false, nextLeaseBusy(i)
	}
	if err := s.Sync(ctx); err != nil {
		return false, errs.Newf(errs.NotReady, "实例 %d 未能同步客体数据，未发送关机命令", i)
	}
	if again, err := s.GuestID(ctx); err != nil || again != id {
		return true, nextLeaseBusy(i)
	}
	if err := commit(id); err != nil {
		return true, err
	}
	if err := ctxErr(ctx); err != nil {
		return true, err
	}
	command, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = s.EmuKill(command)
	return true, nil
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
		return "", false, nextLeaseBusy(i)
	}
	if l.QEMU.PID == 0 {
		if err := bindNext(r, i, q, ""); err != nil {
			return "", false, err
		}
	}
	lock, err := nextLeaseLock(r, i)
	if err != nil {
		return "", false, err
	}
	defer lock.Unlock()
	pinned, err := r.ReadNextLease(i)
	if err != nil || l.LaunchID != pinned.LaunchID || pinned.QEMU != nextProcess(q) {
		return "", false, nextLeaseBusy(i)
	}
	session, err := m.ADB.NextSession(ctx, i, q)
	if err != nil {
		return "", false, err
	}
	m.revokeNextDisplay(ctx, pinned)
	synced, err := drainNext(ctx, i, session, pinned.BootID, func(id string) error {
		now, err := r.ReadNextLease(i)
		if err != nil || now != pinned {
			return nextLeaseBusy(i)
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
	for !nextReleased(r, pinned) {
		if !sleepOrDone(ctx, 150*time.Millisecond) {
			return "", true, errs.Newf(errs.Timeout, "实例 %d 的 QEMU、启动器、运行记录、锁或端口尚未全部释放，已保留启动租约", i)
		}
	}
	final, err := nextLeaseLock(r, i)
	if err != nil {
		return "", true, err
	}
	defer final.Unlock()
	if now, err := r.ReadNextLease(i); err != nil || now != pinned || !nextReleased(r, pinned) {
		return "", true, nextLeaseBusy(i)
	}
	m.retireExitedDisplay(ctx, pinned)
	if err := r.ReleaseNextLease(i); err != nil {
		return "", true, err
	}
	return "emu_kill", true, nil
}
