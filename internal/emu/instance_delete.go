package emu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/appicons"
	"modavd/internal/avd"
	"modavd/internal/diagnostics"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/emu/instancearchive"
	"modavd/internal/emu/provision"
	"modavd/internal/emu/sharedisk"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/pagestate"
	"modavd/internal/root"
)

// Delete removes a stopped instance with all its data. errs.Busy while it runs or is being started / stopped.
//
// The start and stop locks are held during the delete: AUTO-MAS only looks at the status, so a delete could slip in
// while an open has not started qemu yet (status still offline).
//
// An incomplete instance is deleted too, like AUTO-MAS's delete_instance lets NOT_FOUND through to
// delete_instance_files: an older delete may have left mas_<i>.ini with a directory that lost its config.ini,
// and a create killed half-way leaves a directory without the .ini. Neither is a usable instance. Auto-create
// skips the index and an explicit create refuses it. A delete must still work, returning errs.NotFound only
// when none of mas_<i>.ini, mas_<i>.avd and instances.<i> is there.
func (m *Manager) Delete(ctx context.Context, i int) (*DeleteResult, error) {
	return m.deleteInstance(ctx, i, deleteChecks{runLock: root.CurrentPlatform().Linux()})
}

// ResumeStorageRemoval is for the recovery dialog, never for batch deletion.
func (m *Manager) ResumeStorageRemoval(ctx context.Context, i int) (*DeleteResult, error) {
	if err := requireWindows(); err != nil {
		return nil, err
	}
	return m.deleteInstance(ctx, i, deleteChecks{pendingStorage: true})
}

// ResumePendingRemoval may remove remaining files, unlike empty-folder
// cleanup. Revalidate the original attempt under the lifecycle locks.
func (m *Manager) ResumePendingRemoval(ctx context.Context, i int, id string) (*DeleteResult, error) {
	if err := requireWindows(); err != nil {
		return nil, err
	}
	if id == "" {
		return nil, errs.New(errs.InvalidArgument, "缺少继续删除所需的目录标识")
	}
	return m.deleteInstance(ctx, i, deleteChecks{pendingID: id})
}

// ResumeLocalRemoval is a separate, guarded action for an empty default
// directory. An old confirmation must never delete a newly created slot.
func (m *Manager) ResumeLocalRemoval(ctx context.Context, i int, id string) (*DeleteResult, error) {
	if err := requireWindows(); err != nil {
		return nil, err
	}
	if id == "" {
		return nil, errs.New(errs.InvalidArgument, "缺少继续删除所需的目录标识")
	}
	return m.deleteInstance(ctx, i, deleteChecks{localID: id})
}

type deleteChecks struct {
	runLock        bool
	pendingStorage bool
	pendingID      string
	localID        string
}

func (m *Manager) deleteInstance(ctx context.Context, i int, check deleteChecks) (*DeleteResult, error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	in, err := m.instance(i)
	var leftovers []string
	if errs.CodeOf(err) == errs.NotFound || errs.CodeOf(err) == errs.NotReady {
		dir, resolveErr := m.Root.ResolveDeleteDir(i)
		if resolveErr != nil {
			return nil, resolveErr
		}
		if leftovers = provision.Leftovers(m.Root, i); len(leftovers) == 0 {
			return nil, err
		}
		in = &avd.Instance{Index: i, Name: root.AvdName(i), Dir: dir}
	} else if err != nil {
		return nil, err
	}
	// a start's bridge task (emubridge.go): between the boots it restarts, no other lock is held
	taskLock, err := m.tryInstanceLock(i, bridgeTaskLock, "正在启动")
	if err != nil {
		return nil, err
	}
	defer taskLock.Unlock()
	startLock, err := m.tryInstanceLock(i, "start", "正在启动")
	if err != nil {
		return nil, err
	}
	stopLock, err := m.tryInstanceLock(i, "stop", "正在关闭")
	if err != nil {
		startLock.Unlock()
		return nil, err
	}
	bridgeLock, err := m.tryInstanceLock(i, "bridge", "正在装卸执行桥")
	if err != nil {
		startLock.Unlock()
		stopLock.Unlock()
		return nil, err
	}
	// a create still setting the instance up (between its boots no other lock is held); a failed one may go
	createLock, err := m.tryInstanceLock(i, "create", "正在新建")
	if err != nil {
		bridgeLock.Unlock()
		startLock.Unlock()
		stopLock.Unlock()
		return nil, err
	}
	var finish func() error
	unlock := func() {
		if finish != nil {
			if err := finish(); err != nil {
				m.Log.Warnf("共享盘已保留，未能确认剩余引用（%v）", err)
			}
			finish = nil
		}
		createLock.Unlock()
		bridgeLock.Unlock()
		stopLock.Unlock()
		startLock.Unlock()
	}
	if _, running, err := m.qemuOf(i); err != nil {
		unlock()
		return nil, err
	} else if running {
		unlock()
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 未关闭，无法删除", i), map[string]string{errs.Reason: "running"})
	}
	// Linux can unlink a live disk. Even a successful process snapshot may
	// omit the owner. Require positive absence of this instance's run lock;
	// an unreadable, stale or inconsistent lock is not proof of shutdown.
	if check.runLock {
		if _, err := os.Lstat(filepath.Join(in.Dir, "hardware-qemu.ini.lock")); !os.IsNotExist(err) {
			unlock()
			return nil, errs.WithDetails(errs.Newf(errs.Busy, "无法确认实例 %d 是否已完全关闭，暂不能删除", i), map[string]string{errs.Reason: "run_lock"})
		}
	}
	if engine.Next.Runtime().Process == engine.DarwinNextProcess {
		if err := emuboot.NextVacantUnderStop(m.Root, i); err != nil {
			unlock()
			return nil, err
		}
	}
	// All lifecycle locks now exclude creation and reuse. Reject a stale
	// recovery action before touching any unrelated per-index state.
	var storage avd.StorageRemoval
	if check.pendingID != "" {
		storage.PendingID = check.pendingID
		if err := m.Root.CheckPendingRemoval(i, in.Dir, check.pendingID); err != nil {
			unlock()
			return nil, err
		}
	}
	if check.localID != "" {
		if err := m.Root.CheckLocalRemoval(i, check.localID); err != nil {
			unlock()
			return nil, err
		}
	} else if check.pendingStorage {
		storage.External, err = m.Root.PrepareStorageResume(i)
		if err != nil {
			unlock()
			return nil, err
		}
	} else if in.Dir != m.Root.DefaultInstanceDir(i) {
		storage.External = m.Root.RemoveStorage
	} else {
		storage.Local = m.Root.RemoveRegisteredLocal
	}
	if (check.localID != "" || check.pendingID != "") && instancearchive.StageOccupied(m.Root.DefaultInstanceDir(i)) {
		unlock()
		return nil, errs.Newf(errs.NotReady, "实例 %d 有未完成的导入，暂不能继续删除", i)
	}
	// qemu is off; a window program it left behind is ended here, by its recorded PID only.
	if err := ctxErr(ctx); err != nil {
		unlock()
		return nil, err
	}
	m.settleWindowProgram(i, host.Process{}, 2*time.Second, nil)
	if len(leftovers) > 0 {
		m.Log.Warnf("ModAVD 实例 %d 不完整（只剩：%s），可能是上次删除或新建到一半，把这些残留删掉", i,
			strings.Join(leftovers, "、"))
	}
	if err := m.prepareDiagnosticDelete(ctx, i); err != nil {
		unlock()
		return nil, err
	}
	if check.localID == "" && check.pendingID == "" {
		if err := instancearchive.ClearInterrupted(m.Root.DefaultInstanceDir(i)); err != nil {
			unlock()
			return nil, err
		}
	}
	finish, err = sharedisk.GuardRemoval(m.Root.AvdHome(), in.Dir)
	if err != nil {
		unlock()
		return nil, err
	}
	if check.localID != "" {
		err = avd.ResumeLocalRemoval(m.Root, i, check.localID)
	} else {
		err = avd.Delete(m.Root, i, &storage)
	}
	if err != nil {
		unlock()
		return nil, err
	}
	// Confirm it is gone: a later create must not find a half-deleted instance under this index.
	if left := provision.FilesOnDisk(m.Root, i); len(left) > 0 {
		unlock()
		return nil, errs.Newf(errs.Internal, "实例 %d 的部分文件未能删除", i).WithOutput(strings.Join(left, "、")).
			WithAdvice("请关闭占用这些文件的程序，再重试删除")
	}
	_ = hostlaunch.CleanupDataEncryptionImageIfUnused(m.Root)
	if err := appicons.Remove(m.Root, i); err != nil {
		// A cache: a list left behind is not shown for another instance of this index (appicons.Owner).
		m.Log.Infof("实例 %d 的应用图标缓存没删掉: %v", i, err)
	}
	// the next instance made gets this number: it must not come with the deleted one's card size, place and apps
	if err := pagestate.Forget(m.Root.Dir, i); err != nil {
		m.Log.Warnf("删掉实例 %d 的卡片大小和顺序失败: %v", i, err)
	}

	// Clear the task state while its lock still excludes another start.
	m.clearBridgeBoot(i)
	// The lock files can only go once nobody holds them (an open file cannot be deleted).
	unlock()
	taskLock.Unlock()
	m.removeLockFiles(i)
	if len(leftovers) > 0 {
		m.Log.Infof("已清掉 ModAVD 实例 %d 的残留", i)
	} else {
		m.Log.Infof("已删除 ModAVD 实例 %d", i)
	}
	return &DeleteResult{Index: i, Name: in.Name, Path: in.Dir}, nil
}

// ForgetStorage releases an unavailable external slot after user confirmation.
// Unlike Delete it must never remove the instance directory or its marker.
func (m *Manager) ForgetStorage(ctx context.Context, i int) error {
	if err := requireWindows(); err != nil {
		return err
	}
	if !root.ValidIndex(i) {
		return errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", i)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	commit, err := m.Root.PrepareStorageForget(ctx, i)
	if err != nil {
		return err
	}
	busyError := func(reason string) *errs.Error {
		return errs.WithDetail(errs.Newf(errs.Busy, "实例 %d 正在使用，暂不能移除登记", i), errs.Reason, reason)
	}
	forgotten := false
	release := func(kind string, unlock func()) {
		unlock()
		// Windows does not permit unlinking an open lock. Retry only the
		// fixed lock name here, never a new owner's progress or task state.
		if forgotten {
			m.removeInstanceFile(i, m.lockPath(i, kind))
		}
	}
	// Keep the locks through cleanup so a new create cannot race it.
	for _, kind := range []string{bridgeTaskLock, "start", "stop", "bridge", "create", "boot", "guest", "overlay", "window", "watch", "logcat", "proxy"} {
		lock, ok, err := m.tryOperationLock(i, kind)
		if err != nil {
			return err
		}
		if !ok {
			return errs.WithDetail(busyError("locked"), errs.Lock, kind)
		}
		defer release(kind, lock.Unlock)
	}
	if instancearchive.StageOccupied(m.Root.DefaultInstanceDir(i)) {
		return busyError("locked")
	}
	if err := m.Root.CheckPorts(); err != nil {
		return err
	}
	_, running, err := m.qemuOf(i)
	if err != nil {
		return err
	}
	// A detached drive can no longer be matched by its runtime path.
	// Also refuse a live recorded process or any occupied instance port.
	if rec, ok := m.readBootRecord(i); ok && rec.QemuCreated != 0 {
		running = running || (host.Process{PID: rec.QemuPID, Created: rec.QemuCreated}).Alive()
	}
	if running {
		return busyError("running")
	}
	port := m.Root.Ports().Console(i)
	busy, err := host.BusyPorts([]int{port, port + 1, port + 2})
	if err != nil {
		return errs.Wrap(errs.Internal, err, fmt.Sprintf("无法检查实例 %d 的连接端口是否可用", i)).WithOutput(err.Error())
	}
	if len(busy) > 0 {
		return busyError("port_in_use")
	}
	// Diagnostic retirement waits for crash-copy itself. Never hold it here.
	if err := m.prepareDiagnosticDelete(ctx, i); err != nil {
		return err
	}
	crash, ok, err := m.tryOperationLock(i, "crash-copy")
	if err != nil {
		return err
	}
	if !ok {
		return errs.WithDetail(busyError("locked"), errs.Lock, "crash-copy")
	}
	defer release("crash-copy", crash.Unlock)
	config, err := m.Root.LockInstanceConfig(i)
	if err != nil {
		return err
	}
	defer release("config", config.Unlock)
	if err := ctxErr(ctx); err != nil {
		return err
	}
	cleanup := func() error {
		if err := appicons.Remove(m.Root, i); err != nil {
			return err
		}
		return pagestate.Forget(m.Root.Dir, i)
	}
	if err := commit(cleanup); err != nil {
		if errs.CodeOf(err) != errs.Internal {
			return err
		}
		return errs.Wrap(errs.Internal, err, fmt.Sprintf("未能移除实例 %d 的登记，请关闭占用登记文件的程序后重试", i)).WithOutput(err.Error())
	}
	m.clearBridgeBoot(i)
	m.removeLockFiles(i)
	forgotten = true
	return nil
}

// Retire diagnostic history before removing its metadata. Otherwise up to 4 GiB immediately joins the ordinary
// 512 MiB pool. An explicit off value also retries a previous partial cleanup before a repeated delete.
func (m *Manager) prepareDiagnosticDelete(ctx context.Context, i int) error {
	l, err := m.Root.LockInstanceConfig(i)
	if err != nil {
		if errs.CodeOf(err) == errs.NotFound {
			return nil // avd home itself is absent; only metadata can remain
		}
		return err
	}
	meta, err := m.Root.ReadMetadata()
	if err != nil {
		l.Unlock()
		return err
	}
	states, err := diagnostics.Parse(meta.Obj())
	needed := meta.Obj().Get("instances").Obj().Get(strconv.Itoa(i)).Obj().Has("diagnostics")
	if err != nil || !needed {
		l.Unlock()
		return err
	}
	retention, err := m.retentionLock()
	if err != nil {
		l.Unlock()
		return err
	}
	if states[i].Enabled {
		err = diagnostics.Set(m.Root, i, false, time.Now())
	}
	// Do not expose the diagnostic history to another instance's ordinary-pool prune between off and its first
	// cleanup. Only the short selection/deletion phase holds this lock, never a background dump copy.
	if err == nil {
		var plan cleanupPlan
		plan, err = m.diagnosticCleanup(i, false)
		if err == nil {
			_, _, err = applyCleanup(plan, m.Log)
		}
	}
	retention.Unlock()
	l.Unlock()
	if err != nil {
		return err
	}
	if err := m.waitCrashArchiveStopped(ctx, i); err != nil {
		return err
	}
	_, _, err = m.cleanupDiagnostics(ctx, i)
	return err
}

// fileOrDirExists: something is at path. Lstat: a link whose target is gone still occupies the name (and
// avd.Delete refuses to follow it).
func fileOrDirExists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Lstat(path)
	return err == nil
}

// instanceAuxPrefix is what every auxiliary file of instance i under avd\ is
// named with: ".mas_<i>.". The trailing dot is the boundary that keeps mas_1
// from matching mas_10 or mas_12.
func (m *Manager) instanceAuxPrefix(i int) string {
	return "." + root.AvdName(i) + "."
}

// removeInstanceFile removes path only when it is one of instance i's own
// auxiliary files under avd\. A path of another instance is never removed,
// even when a caller computes it wrong: instance numbers are prefixes of each
// other (1 of 10 and 12).
func (m *Manager) removeInstanceFile(i int, path string) {
	if !strings.EqualFold(filepath.Dir(path), m.Root.AvdHome()) ||
		!strings.HasPrefix(filepath.Base(path), m.instanceAuxPrefix(i)) {
		return
	}
	// Linux permits unlinking an open lock, splitting a waiting writer and a new
	// caller onto two inodes. Keep these fixed per-index lock files for reuse.
	// Apple Silicon uses flock too: its queued create may own the create lock
	// before Delete's cleanup runs, so keep that fixed lock identity as well.
	p := root.CurrentPlatform()
	if strings.HasSuffix(path, ".lock") &&
		(p.Linux() || p.AppleSilicon() && filepath.Base(path) == m.instanceAuxPrefix(i)+"create.lock") {
		return
	}
	os.Remove(path)
}

// removeLockFiles deletes the lock files, the setup marker, create's progress / cancellation files, the clock source
// record and the boot record (after Delete); best effort. Only instance i's own files go (removeInstanceFile).
func (m *Manager) removeLockFiles(i int) {
	for _, kind := range []string{"start", "boot", "stop", "watch", "logcat", "bridge", "create", "proxy", "disk", "overlay", "overlaymark", "crash-copy", "window"} {
		m.removeInstanceFile(i, m.lockPath(i, kind))
	}
	m.removeInstanceFile(i, m.stoppedQemuPath(i))
	m.removeInstanceFile(i, m.setupMarkerPath(i))
	m.removeInstanceFile(i, m.windowRecordPath(i))
	m.removeInstanceFile(i, m.readiness().Path(i))
	m.removeInstanceFile(i, m.overlayMarkPath(i))
	m.removeInstanceFile(i, m.createProgressPath(i))
	m.removeInstanceFile(i, m.bootProgressStore().ProgressPath(i))
	m.removeInstanceFile(i, m.bootProgressStore().HistoryPath(i))
	m.removeInstanceFile(i, m.reclaimHistoryPath(i))
	m.removeInstanceFile(i, m.lockPath(i, bridgeTaskLock))
	m.removeInstanceFile(i, m.lockPath(i, bridgeBootLock))
	m.removeInstanceFile(i, m.creationAttempt().CancelPath(i))
	m.removeInstanceFile(i, m.guestLockPath(i))
	m.removeInstanceFile(i, m.localeBootPath(i))
	m.removeInstanceFile(i, m.zoneBootPath(i))
	m.removeInstanceFile(i, m.clocksourcePath(i))
	m.removeBootRecord(i)
	m.removeInstanceFile(i, m.nextServiceBootPath(i))
}
