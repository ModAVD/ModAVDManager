package emu

// modavd clone <i> (ModAVD/ModAVD#239): a new instance that is a full copy of a stopped one, with its games, logins
// and settings. The new one gets the next free index (so its own ports and adb serial); everything else is the
// source's: its config.ini (memory, cores, frame rate, resolution, sound ...) and its part of mas-avd.json
// (language, time zone, bridge, data disk mode ...), less what belongs to one instance only (creation state,
// diagnostics, boss key: the copy gets the default of its index).
//
// By default the disks are copied whole. Shared copies reference an immutable
// snapshot with one writable overlay per instance. Existing independent
// disks can be compared by content with disk share.
// Inside an instance the data disk is a qcow2 overlay over
// a base image next to it, named relatively (userdata-qemu.img.qcow2 -> userdata-qemu.img): copying the directory
// keeps that chain inside the copy. A backing named by an absolute path inside the source directory is renamed to the
// relative name in the copy (qemu-img rebase -u: same bytes, only the header changes). The overlays that sit on the
// root's read-only system image (the classic system and vendor ones, the new engine's key disk: engine.Spec's
// SharedOverlays) are copied whole with their backing; the new engine's key disk is checked first, since a copy
// without its backing does not boot. Any other disk whose backing is outside the source directory is flattened into a
// standalone image (qemu-img convert), so the copy never depends on someone else's file.
//
// Not copied: snapshots (every boot is cold), the emulator's per-launch files (hardware-qemu.ini and
// emu-launch-params.txt, written again at each launch with the instance's own paths), lock files and leftovers of an
// interrupted compact. The device identity inside the guest (Android ID, GSF ID) is copied as it is: changing it
// would log the games out, which is what the copy is for.
//
// Before anything is written the volume must have room for the copy plus cloneHeadroom; a failed or canceled clone
// removes the half-made directory, its metadata and its lock files, so nothing of it is listed or left behind.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/appicons"
	"modavd/internal/avd"
	"modavd/internal/bosskey"
	emuboot "modavd/internal/emu/boot"
	emubridge "modavd/internal/emu/bridge"
	"modavd/internal/emu/clonetree"
	"modavd/internal/emu/disk"
	"modavd/internal/emu/provision"
	"modavd/internal/emu/sharedisk"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// CloneRequest is `modavd clone <i>`'s options.
type CloneRequest struct {
	Shared     bool // keep private writes over one immutable data disk
	StorageDir string
	Title      string // "" = the new AVD name, like create
	Progress   func(Progress)
}

// CloneResult is the new instance and where it came from.
type CloneResult struct {
	Shared      *SharedDiskResult `json:"shared,omitempty"`
	Source      int               `json:"source"`
	Instance    InstanceInfo      `json:"instance"`
	CopiedBytes int64             `json:"copied_bytes"`
}

// cloneHeadroom is kept free on the volume beyond the copy itself: a volume filled to the last byte would stall the
// instances running from it.
const cloneHeadroom = clonetree.Headroom

// Hooks for the tests: qemu-img (a fake answers in tests; nothing real is started), the free space and the sparse
// copy.
var (
	cloneRunQemuImg     = (*Manager).runQemuImg
	cloneDiskFree       = func(path string) (uint64, error) { return hostDiskFree(path) }
	cloneSparseCopyFile = clonetree.CopySparse
	// cloneSparseCopy: sparseCopyFile can keep a file's holes on this platform, so the plan may count what it
	// occupies. Where it cannot (the ordinary copy writes the whole length) the plan counts the full length.
	cloneSparseCopy = clonetree.KeepsHoles()
)

// cloneMetaDrop are the keys of instances.<i> that belong to the source alone.
var cloneMetaDrop = []string{"creationState", "creationError", "creationLog", "diagnostics", "diagnosticsSince", nextGrowthKey,
	bosskey.MetaKey, avd.NextBridgeKey} // a new instance has neither bridge consent nor a pending transaction

// Cloning, export and shared disk operations take the same locks as compact. A held
// disk lock alone does not tell us which operation owns it.
func (m *Manager) lockInstanceForDiskOp(i int, blocked string) (func(), error) {
	kinds := []struct{ kind, what string }{
		{"disk", "正在执行其他磁盘操作"},
		{"start", "正在启动"},
		{"stop", "正在关闭"},
		{"bridge", "正在装卸执行桥"},
		{"create", "正在新建"},
	}
	var locks []*host.FileLock
	unlock := func() {
		for k := len(locks) - 1; k >= 0; k-- {
			locks[k].Unlock()
		}
	}
	for _, kw := range kinds {
		l, ok, err := host.TryLock(m.lockPath(i, kw.kind))
		if err != nil {
			unlock()
			return nil, errs.Wrap(errs.Internal, err, "无法确认实例是否正被其他操作使用").WithOutput(m.lockPath(i, kw.kind) + ": " + err.Error())
		}
		if !ok {
			unlock()
			return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d %s，%s", i, kw.what, blocked),
				map[string]string{errs.Reason: "locked", errs.Lock: kw.kind})
		}
		locks = append(locks, l)
	}
	return unlock, nil
}

// cloneSourceEngine reads instance i's engine for Clone through the same
// strict read the write entries use (readInstanceEngine): an unreadable
// mas-avd.json, an engine that is not a string, or one this version does not
// know refuses the copy instead of being taken for classic. A variable for
// tests.
var cloneSourceEngine = func(m *Manager, i int) (engine.Kind, error) {
	return readInstanceEngine(m, i, "没有复制")
}

// Clone copies stopped instance src into a new instance (see the top of this file). errs.Busy while src runs or is
// being started, stopped, bridged, created or compacted; errs.PrecheckFailed when the volume has no room for the copy;
// errs.Canceled when ctx ends (the half-made copy is removed).
func (m *Manager) Clone(ctx context.Context, src int, req CloneRequest) (*CloneResult, error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	in, err := m.instance(src)
	if err != nil {
		return nil, err
	}
	// The source's engine, read strictly: an unreadable or unknown value is
	// refused here rather than shown as classic like the list does.
	kind, err := cloneSourceEngine(m, src)
	if err != nil {
		return nil, err
	}
	spec, err := avd.NewInstanceSpec(kind)
	if err != nil {
		// The engine choice (the preview mechanism, when one is still behind it,
		// and the host) is checked before any disk is copied (RegisterCopy
		// checks again before it registers the copy).
		return nil, err
	}
	if err := requireEngineFeature(spec, spec.Features.Clone, "复制实例"); err != nil {
		return nil, err
	}
	if err := m.creationAttempt().RequireReady(src, "不能复制"); err != nil {
		return nil, err
	}
	if err := avd.ValidateTitle(req.Title); err != nil {
		return nil, err
	}
	if _, err := m.Root.EnsureMetadata(); err != nil {
		return nil, err
	}
	unlockSrc, err := m.lockInstanceForDiskOp(src, "无法复制")
	if err != nil {
		return nil, err
	}
	defer unlockSrc()
	// Revalidate the engine and path after acquiring the lifecycle locks.
	current, err := m.instance(src)
	if err != nil {
		return nil, err
	}
	lockedKind, err := cloneSourceEngine(m, src)
	if err != nil {
		return nil, err
	}
	if current.Dir != in.Dir || kind != lockedKind {
		return nil, errs.New(errs.Busy, "实例配置已变更，请重新复制")
	}
	in = current
	if err := m.requireDiskStopped(ctx, in, spec, "无法复制", "请先正常关闭原实例，再复制"); err != nil {
		return nil, err
	}
	insts, err := avd.List(m.Root)
	if err != nil {
		return nil, err
	}
	existing := map[int]bool{}
	for _, x := range insts {
		existing[x.Index] = true
	}
	dst, err := m.allocator().NextIndexAt(existing, req.StorageDir)
	if err != nil {
		return nil, err
	}
	copier := m.cloneFiles()
	// Only an explicitly uninitialized instance may have no data disk yet.
	// A missing field in a legacy registration is not evidence of first boot.
	initialized, known := m.Root.InstanceMeta(src).Get("initialized").BoolVal()
	copier.BeforeFirstBoot = known && !initialized
	copier.RequireKeyDisk = initialized && in.NextPlay()
	var shared *SharedDiskResult
	var plan *sharedisk.Plan
	progress := req.Progress
	if req.Shared {
		if filepath.Dir(in.Dir) != m.Root.AvdHome() || req.StorageDir != "" {
			return nil, errs.New(errs.Unsupported, "共享数据盘仅支持默认实例目录")
		}
		plan, err = m.sharedVolume(in, spec, progress).Prepare(ctx, "clone")
		if err != nil {
			return nil, err
		}
		defer plan.Close()
		shared = &plan.Result
		copier.SharedImage = plan.Image()
		if progress != nil {
			progress = func(p Progress) { p.Done = 900 + p.Percent(); p.Total = 1000; req.Progress(p) }
		}
	}

	imageDir := filepath.Join(m.Root.RuntimeSDK(), filepath.Clean(in.Config.Value("image.sysdir.1")))
	files, need, err := copier.Plan(ctx, in.Dir, spec, imageDir)
	if err != nil {
		return nil, err
	}
	parent := m.Root.AvdHome()
	if req.StorageDir != "" {
		if !spec.Features.StorageDir {
			return nil, errs.New(errs.Unsupported, "只有 Windows 新引擎支持选择实例存放目录")
		}
		parent, err = m.Root.StorageParent(req.StorageDir)
		if err != nil {
			return nil, err
		}
	}
	free, err := cloneDiskFree(parent)
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法读取实例所在磁盘的可用空间").WithOutput(err.Error())
	}
	if want := uint64(need) + cloneHeadroom; free < want {
		return nil, errs.WithDetails(errs.Newf(errs.PrecheckFailed,
			"复制实例 %d 要约 %s 可用空间，%s 所在磁盘只剩 %s", src, gib(int64(want)), parent, gib(int64(free))).
			WithAdvice(fmt.Sprintf("先腾出约 %s 再复制", gib(int64(want-free)))), map[string]string{errs.Reason: "disk_space"})
	}

	lock, err := m.creationAttempt().Begin(ctx, dst)
	if err != nil {
		return nil, err
	}
	dstDir := filepath.Join(parent, root.AvdName(dst)+".avd")
	if len(provision.FilesOnDisk(m.Root, dst)) != 0 {
		lock.Unlock()
		return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在", root.AvdName(dst))
	}
	// Mkdir: a create racing for the same index loses here (or we do) instead of sharing the directory.
	if err := os.Mkdir(dstDir, 0o700); err != nil {
		lock.Unlock()
		if errors.Is(err, fs.ErrExist) {
			return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在", root.AvdName(dst))
		}
		return nil, errs.Wrap(errs.Internal, err, "无法创建新实例的文件夹").WithOutput(dstDir + ": " + err.Error())
	}
	var undoStorage func() error
	if req.StorageDir != "" {
		undoStorage, err = m.registerStorage(dst, dstDir)
		if err != nil {
			os.Remove(dstDir)
			lock.Unlock()
			return nil, err
		}
	}
	// What is left when a file stays open is not listed and its index is skipped; only Delete clears it.
	rollback := func() error {
		var left error
		if undoStorage != nil {
			left = undoStorage()
		} else {
			left = avd.RemoveTree(dstDir)
		}
		os.Remove(avd.IniPath(m.Root, dst))
		m.Root.RemoveInstanceMeta(dst)
		lock.Unlock()
		m.removeLockFiles(dst)
		if left != nil {
			m.Log.Warnf("复制没有完成，实例 %d 的部分文件没有删掉（可以运行 modavd delete %d --yes 删除）：%v", dst, dst, left)
		}
		return left
	}
	canceled := func() error {
		if rollback() != nil {
			return errs.Wrap(errs.Canceled, ctx.Err(), fmt.Sprintf("已取消复制，但实例 %d 的部分文件没有删掉", dst)).
				WithAdvice(fmt.Sprintf("关掉占用这些文件的程序后运行 modavd delete %d --yes", dst))
		}
		return errs.Wrap(errs.Canceled, ctx.Err(), "已取消复制，没复制完的实例已删掉")
	}
	m.Log.Infof("正在把 ModAVD 实例 %d 复制成实例 %d（约 %s）", src, dst, copier.Amount(need, need))
	copied, err := copier.Copy(ctx, src, in.Dir, dstDir, files, need, progress)
	if err != nil {
		if ctx.Err() != nil {
			return nil, canceled()
		}
		rollback()
		return nil, err
	}
	// The last block can finish after a cancel that came too late for the copy to see: check once more before the
	// new instance is registered, and roll back as any canceled copy.
	if ctx.Err() != nil {
		return nil, canceled()
	}

	if plan != nil {
		if err = plan.RegisterCopy(ctx, dstDir); err != nil {
			rollback()
			return nil, err
		}
		// Publish the registration only after the shared object is sealed.
		// A crash before the swap can then roll back just the source, without
		// ever exposing a second registered instance with a dangling backing.
		if err = plan.Commit(ctx); err != nil {
			rollback()
			return nil, err
		}
	}
	meta := m.Root.InstanceMeta(src)
	if meta == nil {
		meta = jsonord.NewObject().Obj()
	}
	for _, k := range cloneMetaDrop {
		meta.Delete(k)
	}
	meta.Set("createdAt", jsonord.NewString(root.NowISO()))
	if _, err := avd.RegisterCopy(m.Root, dst, in.Config, req.Title, meta); err != nil {
		rollback()
		if plan != nil && plan.ChangedSource() {
			return nil, errs.Wrap(errs.CodeOf(err), err, fmt.Sprintf("登记副本失败，源实例已切换到共享数据盘（%v）", err)).WithAdvice("可继续使用源实例，或在关机后解除共享")
		}
		return nil, err
	}
	if err := appicons.Copy(m.Root, src, dst); err != nil {
		// A cache: the copy gets its own list the next time it runs.
		m.Log.Infof("应用图标缓存没有带到实例 %d: %v", dst, err)
	}
	lock.Unlock()
	m.Log.Infof("已把 ModAVD 实例 %d 复制成实例 %d", src, dst)
	newIn, err := m.instance(dst)
	if err != nil {
		return nil, err
	}
	return &CloneResult{Source: src, Instance: m.instanceInfo(ctx, newIn, nil, nil), CopiedBytes: copied, Shared: shared}, nil
}

// cloneFiles binds the file copier to this root's qemu-img and config lock.
func (m *Manager) cloneFiles() clonetree.Copier {
	return clonetree.Copier{
		RunImage: func(ctx context.Context, t time.Duration, a ...string) ([]byte, []byte, int, error) {
			return cloneRunQemuImg(m, ctx, t, a...)
		},
		DiskFree: cloneDiskFree, SparseCopy: cloneSparseCopyFile, KeepsHoles: cloneSparseCopy, LockConfig: m.Root.LockInstanceConfig, BackupDirs: []string{installerXBackupDir, emubridge.BackupDir},
	}
}

// SharedDiskResult describes one instance's private overlay and the
// immutable disk object it uses, if any.
type SharedDiskResult = sharedisk.Result

func (m *Manager) requireDiskStopped(ctx context.Context, in *avd.Instance, spec engine.Spec, blocked, advice string) error {
	if err := m.overlayPendingError(in.Index); err != nil {
		return err
	}
	if err := disk.CheckCompactRecovery(disk.CompactTempPath(in, spec)); err != nil {
		return err
	}
	// Some Linux launchers release their run lock just after stop returns.
	// Never remove a lock on the user's behalf. Recheck both the process
	// and the lock, with a bounded, cancelable grace period.
	waitForLock := in.Engine.Runtime().Process == engine.LinuxNextProcess
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if _, running, err := m.qemuOf(in.Index); err != nil {
			return err
		} else if running {
			return errs.WithDetail(errs.Newf(errs.Busy, "ModAVD 实例 %d 未关闭，%s", in.Index, blocked).
				WithAdvice(advice), errs.Reason, "running")
		}

		if !waitForLock {
			break
		}
		_, err := os.Lstat(filepath.Join(in.Dir, "hardware-qemu.ini.lock"))
		if os.IsNotExist(err) {
			break
		}
		if err != nil || !time.Now().Before(deadline) {
			return errs.WithDetail(errs.Newf(errs.Busy, "无法确认实例 %d 已完全关闭，暂不能操作数据盘", in.Index), errs.Reason, "run_lock")
		}
		if !sleepOrDone(ctx, 50*time.Millisecond) {
			return ctxErr(ctx)
		}
	}
	if engine.Next.Runtime().Process == engine.DarwinNextProcess {
		if err := emuboot.NextVacantUnderStop(m.Root, in.Index); err != nil {
			return err
		}
	}
	if filepath.Dir(in.Dir) == m.Root.AvdHome() {
		return sharedisk.Recover(in.Dir)
	}
	return nil
}

func (m *Manager) sharedVolume(in *avd.Instance, spec engine.Spec, progress func(Progress)) sharedisk.Volume {
	v := sharedisk.Volume{
		Overlay: filepath.Join(in.Dir, spec.DataDiskOverlay()), Local: filepath.Join(in.Dir, spec.DataDiskBacking()),
		Run: m.cloneFiles().RunImage, Free: cloneDiskFree, CopyBase: m.cloneFiles().CopyBase,
		Warn: func(err error) { m.Log.Warnf("共享盘已保留，未能确认剩余引用（%v）", err) },
	}
	if progress != nil {
		v.Progress = func(step string, n, total int) {
			p := Progress{Step: step, Total: 1000}
			switch step {
			case "hash":
				p.Done = 350 * n / total
				p.Message = fmt.Sprintf("正在计算数据块哈希（%d%%）", 100*n/total)
			case "store":
				p.Done, p.Message = 400, "正在创建只读共享盘"
			case "layer":
				p.Done, p.Message = 600, "正在生成独立写入层"
			case "compare":
				p.Done, p.Message = 750, "正在逐字节核对数据盘"
			}
			progress(p)
		}
	}
	return v
}

func sharedDiskBlocked(action string) string {
	switch action {
	case "share":
		return "无法合并数据盘"
	case "shared":
		return "无法查看共享数据盘占用"
	case "verify-shared":
		return "无法校验共享数据盘"
	case "detach":
		return "无法解除数据盘共享"
	default:
		return "无法操作共享数据盘"
	}
}

// SharedDisk handles existing disks under the same ownership checks as
// Clone. A reference always stays in the same avd home as its object.
func (m *Manager) SharedDisk(ctx context.Context, i int, action string, progress func(Progress)) (*SharedDiskResult, error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	blocked := sharedDiskBlocked(action)
	unlock, err := m.lockInstanceForDiskOp(i, blocked)
	if err != nil {
		return nil, err
	}
	defer unlock()
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	kind, err := readInstanceEngine(m, i, blocked)
	if err != nil {
		return nil, err
	}
	spec, err := avd.EngineSpec(kind)
	if err != nil {
		return nil, err
	}
	if err = requireEngineFeature(spec, spec.Kind == engine.Next && spec.Features.Clone, "共享数据盘"); err != nil {
		return nil, err
	}
	if err = m.creationAttempt().RequireReady(i, blocked); err != nil {
		return nil, err
	}
	if err = m.requireDiskStopped(ctx, in, spec, blocked, "请先正常关闭该实例并确认已关机"); err != nil {
		return nil, err
	}
	if filepath.Dir(in.Dir) != m.Root.AvdHome() {
		return nil, errs.New(errs.Unsupported, "共享数据盘仅支持默认实例目录")
	}
	plan, err := m.sharedVolume(in, spec, progress).Prepare(ctx, action)
	if err != nil {
		return nil, err
	}
	defer plan.Close()
	if err = plan.Commit(ctx); err != nil {
		return nil, err
	}
	return &plan.Result, nil
}
