package emu

import (
	"context"
	"path/filepath"
	"strconv"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// LockManagerPort marks the GUI's TCP port for already running and future
// instances. As with the other lifecycle locks, the empty file stays so that
// a new listener and all probes refer to the same file even during restart.
func LockManagerPort(r *root.Root, port int) (release func(), ok bool, err error) {
	path := filepath.Join(host.ManagerPortDir(r.Dir), strconv.Itoa(port))
	lock, ok, err := host.Lock(path, 100*time.Millisecond)
	if !ok || err != nil {
		return nil, ok, err
	}
	return lock.Unlock, true, nil
}

// compactBusy probes a kernel lock, never the existence of its persistent file.
// Compact takes disk before all lifecycle locks and releases it last. Its other
// acquisitions never wait, so a concurrent lifecycle operation can safely win.
func (m *Manager) compactBusy(i int) error {
	held, err := host.ExclusiveLockHeld(m.lockPath(i, "disk"))
	if err != nil {
		return errs.Wrap(errs.Internal, err, "无法检查实例的数据盘是否正被使用").WithOutput(m.lockPath(i, "disk") + ": " + err.Error())
	}
	if held {
		return errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正在整理磁盘，请等整理结束后重试", i), map[string]string{errs.Reason: "locked", errs.Lock: "disk"})
	}
	return nil
}

// tryOperationLock closes the check/lock race: if compact acquired disk after
// our first probe and then won kind, probe again before reporting another reason.
// A successful start/stop/bridge/create lock prevents compact from acquiring its
// full set. Other callers still receive the busy reason while compact is active.
func (m *Manager) tryOperationLock(i int, kind string) (*host.FileLock, bool, error) {
	if err := m.compactBusy(i); err != nil {
		return nil, false, err
	}
	l, ok, err := host.TryLock(m.lockPath(i, kind))
	if err != nil {
		return nil, false, errs.Wrap(errs.Internal, err, "无法确认实例是否正被其他操作使用").WithOutput(m.lockPath(i, kind) + ": " + err.Error())
	}
	if !ok {
		err = m.compactBusy(i)
	}
	return l, ok, err
}

const (
	// how long a start waits for an earlier start / stop of the same instance
	startLockWait     = DefaultBootTimeout + 300*time.Second
	stopLockWait      = 60 * time.Second
	adbCleanupTimeout = 2 * time.Second
	adbAdmissionWait  = adbCleanupTimeout + time.Second
)

// lockPath is <root>\avd\.mas_<i>.<kind>.lock, kind "start" (held for a whole start), "boot" (from launch until
// Android booted: no re-registration then), "stop", "watch" (watch/), or "logcat" (the capture writer's life).
func (m *Manager) lockPath(i int, kind string) string {
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+"."+kind+".lock")
}

// Serialize the final idle check and kill-server with admission, not with
// whole boots. While holding this root lock cleanup only probes instance
// locks, never waits for them. Starts and creates keep their own locks.
func (m *Manager) adbIdleLock(ctx context.Context) (*host.FileLock, error) {
	path := filepath.Join(m.Root.AvdHome(), ".adb-idle.lock")
	deadline := time.Now().Add(adbAdmissionWait)
	for {
		// Like lock, try once before checking cancellation. A canceled
		// resume still needs to enter setup to run its shutdown cleanup.
		if lock, ok, err := host.TryLock(path); err != nil || ok {
			return lock, err
		}
		if time.Now().After(deadline) {
			return nil, errs.New(errs.Busy, "正在结束私有 adb server，请稍后重试")
		}
		if !sleepOrDone(ctx, 50*time.Millisecond) {
			return nil, ctxErr(ctx)
		}
	}
}

func (m *Manager) takeCreateLock(ctx context.Context, i int) (*host.FileLock, error) {
	gate, err := m.adbIdleLock(ctx)
	if err != nil {
		return nil, err
	}
	defer gate.Unlock()
	return m.tryInstanceLock(i, "create", "正在新建")
}

func (m *Manager) lock(ctx context.Context, i int, kind string, wait time.Duration, what string) (*host.FileLock, error) {
	l, ok, err := m.tryOperationLock(i, kind)
	if err != nil {
		return nil, err
	}
	if ok {
		return l, nil
	}
	m.Log.Infof("实例 %d %s，等它做完再继续", i, what)
	deadline := time.Now().Add(wait)
	for {
		if err := ctx.Err(); err != nil {
			return nil, errs.Wrap(errs.Canceled, err, "已取消")
		}
		select {
		case <-ctx.Done():
			return nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		case <-time.After(100 * time.Millisecond):
		}
		l, ok, err = m.tryOperationLock(i, kind)
		if err != nil {
			return nil, err
		}
		if ok {
			return l, nil
		}
		if time.Now().After(deadline) {
			return nil, errs.WithDetails(errs.Newf(errs.Busy, "实例 %d %s，等了 %.0f 秒仍没做完", i, what, wait.Seconds()), map[string]string{errs.Reason: "locked", errs.Lock: kind})
		}
	}
}

// booting: some modavd process is between launch and boot completion of instance i (holds its boot lock).
func (m *Manager) booting(i int) bool { return m.lockHeld(i, "boot") }

// stopping: some modavd process is stopping instance i.
func (m *Manager) stopping(i int) bool { return m.lockHeld(i, "stop") }

// lockBridgeOperation takes instance i's bridge lock: shared across bridge, Play Store, GLES 3.2, KernelSU,
// and Next app-root operations that touch the writable overlay or guest push directory.
func (m *Manager) lockBridgeOperation(i int) (*host.FileLock, error) {
	lock, ok, err := m.tryOperationLock(i, "bridge")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正在装卸执行桥、Google Play 商店或改 GLES 3.2 开关，稍后再试", i),
			map[string]string{errs.Reason: "locked", errs.Lock: "bridge"})
	}
	return lock, nil
}

// guestLockPath is <root>\avd\.mas_<i>.guest.lock, held while a modavd process does something in the guest that a
// zygote restart would break (InstallAPK). A start that owes the Vulkan fix of this boot (setup marker) mounts it, which
// restarts zygote, only when it can take this lock.
func (m *Manager) guestLockPath(i int) string {
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".guest.lock")
}

// lockHeld: some process (this one included: the lock is per handle) holds lock kind of instance i right now.
//
// It looks with a shared byte-range lock (host.ExclusiveLockHeld), so concurrent queries never take each other for
// the process that holds the lock. Where that probe is not available it takes the lock itself for an instant.
func (m *Manager) lockHeld(i int, kind string) bool {
	path := m.lockPath(i, kind)
	if held, err := host.ExclusiveLockHeld(path); err == nil {
		return held
	}
	l, ok, err := host.TryLock(path)
	if err != nil {
		return false
	}
	if !ok {
		return true
	}
	l.Unlock()
	return false
}

// tryInstanceLock takes lock kind of instance i now or fails with errs.Busy ("ModAVD 实例 0 正在启动，无法删除").
func (m *Manager) tryInstanceLock(i int, kind, what string) (*host.FileLock, error) {
	l, ok, err := m.tryOperationLock(i, kind)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d %s，无法删除", i, what), map[string]string{errs.Reason: "locked", errs.Lock: kind})
	}
	return l, nil
}
