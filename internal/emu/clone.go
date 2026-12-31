package emu

// modavd clone <i> (ModAVD/ModAVD#239): a new instance that is a full copy of a stopped one, with its games, logins
// and settings. The new one gets the next free index (so its own ports and adb serial); everything else is the
// source's: its config.ini (memory, cores, frame rate, resolution, sound ...) and its part of mas-avd.json
// (language, time zone, bridge, data disk mode ...), less what belongs to one instance only (creation state,
// diagnostics, boss key: the copy gets the default of its index).
//
// The disks are copied whole, so the two never share a file. Inside an instance the data disk is a qcow2 overlay over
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
	emubridge "modavd/internal/emu/bridge"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/appicons"
	"modavd/internal/avd"
	"modavd/internal/bosskey"
	"modavd/internal/emu/clonetree"
	"modavd/internal/emu/disk"
	"modavd/internal/emu/provision"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// CloneRequest is `modavd clone <i>`'s options.
type CloneRequest struct {
	StorageDir string
	Title      string // "" = the new AVD name, like create
	Progress   func(Progress)
}

// CloneResult is the new instance and where it came from.
type CloneResult struct {
	Source      int          `json:"source"`
	Instance    InstanceInfo `json:"instance"`
	CopiedBytes int64        `json:"copied_bytes"`
}

// cloneHeadroom is kept free on the volume beyond the copy itself: a volume filled to the last byte would stall the
// instances running from it.
const cloneHeadroom = 2 << 30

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

// lockInstanceForClone takes the source's locks so nobody boots, stops, bridges, creates or compacts it while it is
// copied (the same set as compact). errs.Busy when one is held; the func releases them.
func (m *Manager) lockInstanceForClone(i int) (func(), error) {
	kinds := []struct{ kind, what string }{
		{"disk", "正在整理磁盘"},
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
			return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d %s，无法复制", i, kw.what),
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
	// The engine's clone capability, before any copy starts: the new engine's
	// first version does not support it (a cloned instance does not boot,
	// ENGINE-DESIGN §7.13), and an unknown engine has no capabilities at all.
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
	unlockSrc, err := m.lockInstanceForClone(src)
	if err != nil {
		return nil, err
	}
	defer unlockSrc()
	if err := m.overlayPendingError(src); err != nil {
		return nil, err
	}
	if err := disk.CheckCompactRecovery(disk.CompactTempPath(in, spec)); err != nil {
		return nil, err
	}
	if _, running, err := m.qemuOf(src); err != nil {
		return nil, err
	} else if running {
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 未关闭，无法复制", src).
			WithAdvice("请先正常关闭原实例，再复制"), map[string]string{errs.Reason: "running"})
	}

	imageDir := filepath.Join(m.Root.RuntimeSDK(), filepath.Clean(in.Config.Value("image.sysdir.1")))
	files, need, err := m.cloneFiles().Plan(ctx, in.Dir, spec, imageDir)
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
	if err := os.Mkdir(dstDir, 0o755); err != nil {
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
	m.Log.Infof("正在把 ModAVD 实例 %d 复制成实例 %d（约 %s）", src, dst, gib(need))
	copied, err := m.cloneFiles().Copy(ctx, src, in.Dir, dstDir, files, need, req.Progress)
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
	return &CloneResult{Source: src, Instance: m.instanceInfo(ctx, newIn, nil, nil), CopiedBytes: copied}, nil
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
