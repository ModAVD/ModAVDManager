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
// delete_instance_files: os.RemoveAll goes on past a file it cannot delete (a data disk held by a virus scanner), so a
// failed delete leaves mas_<i>.ini with a directory that lost its config.ini, and a create killed half-way leaves a
// directory without the .ini. Neither is listed, auto-create skips the index, and an explicit create refuses it;
// without this the retry the error advises would end in "不存在". errs.NotFound only when none of mas_<i>.ini,
// mas_<i>.avd and instances.<i> is there.
func (m *Manager) Delete(ctx context.Context, i int) (*DeleteResult, error) {
	if err := requireLifecycle(); err != nil {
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
	unlock := func() {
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
	if root.CurrentPlatform().Linux() {
		if _, err := os.Lstat(filepath.Join(in.Dir, "hardware-qemu.ini.lock")); !os.IsNotExist(err) {
			unlock()
			return nil, errs.WithDetails(errs.Newf(errs.Busy, "无法确认实例 %d 的模拟器运行锁已释放，暂不能删除", i), map[string]string{errs.Reason: "run_lock"})
		}
	}
	if engine.Next.Runtime().Process == engine.DarwinNextProcess {
		if err := emuboot.NextVacantUnderStop(m.Root, i); err != nil {
			unlock()
			return nil, err
		}
	}
	// qemu is off; a window program it left behind is ended here, by its recorded PID only.
	m.settleWindowProgram(i, host.Process{}, 2*time.Second, nil)
	if len(leftovers) > 0 {
		m.Log.Warnf("ModAVD 实例 %d 不完整（只剩：%s），可能是上次删除或新建到一半，把这些残留删掉", i,
			strings.Join(leftovers, "、"))
	}
	if err := m.prepareDiagnosticDelete(ctx, i); err != nil {
		unlock()
		return nil, err
	}
	if err := instancearchive.ClearInterrupted(m.Root.DefaultInstanceDir(i)); err != nil {
		unlock()
		return nil, err
	}
	if err := avd.Delete(m.Root, i, m.Root.RemoveStorage); err != nil {
		unlock()
		return nil, err
	}
	// Confirm it is gone: a later create must not find a half-deleted instance under this index.
	if left := provision.FilesOnDisk(m.Root, i); len(left) > 0 {
		unlock()
		return nil, errs.Newf(errs.Internal, "ModAVD 实例 %d 没有删干净，还剩：%s", i, strings.Join(left, "、")).
			WithAdvice(fmt.Sprintf("关掉占用这些文件的程序后再运行一次 modavd delete %d --yes，会接着删", i))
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

// Retire diagnostic history before removing its metadata. Otherwise up to 4 GiB immediately joins the ordinary
// 1 GiB pool. An explicit off value also retries a previous partial cleanup before a repeated delete.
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
