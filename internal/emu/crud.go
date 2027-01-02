package emu

import (
	"context"
	"fmt"
	"modavd/internal/emu/provision"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

// registerStorage gives create and clone the same rollback, bound to the
// directory whose ownership was recorded, while their instance lock is held.
func (m *Manager) registerStorage(i int, dir string) (func() error, error) {
	if err := m.Root.RegisterStorage(i, dir); err != nil {
		return nil, err
	}
	return func() error { return m.Root.RemoveStorage(i, dir) }, nil
}

// Create makes a new instance (validated options, free index and ports), sets it up with one headless boot
// (createinit.go) and returns it, stopped. req.Resume runs that setup again on an instance whose setup failed.
func (m *Manager) Create(ctx context.Context, req CreateRequest) (_ *InstanceInfo, retErr error) {
	index := -1
	if req.Index != nil {
		index = *req.Index
	}
	defer func() {
		if retErr != nil && errs.DetailsOf(retErr)[errs.InstanceExists] == "" {
			retErr = m.withCreateErrorState(index, retErr, false)
		}
	}()
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	if req.StorageDir != "" {
		if req.Resume {
			return nil, errs.New(errs.InvalidArgument, "重试初始化时不能更改实例存放目录")
		}
		if err := m.CreateSpaceError(req.StorageDir); err != nil {
			return nil, err
		}
	}
	if req.Resume {
		if req.StockInstaller {
			return nil, errs.New(errs.InvalidArgument, "恢复新建时不能更改应用安装器选项")
		}
		return m.resumeCreate(ctx, req)
	}
	regionalSettings, err := m.newRegional(req.Language, req.TimeZone)
	if err != nil {
		return nil, err
	}
	// no size given: 自动扩盘 (autogrow.go)
	manualDisk := req.DataPartitionGB != nil
	spec, err := avd.CreateSpec(req.Engine)
	if err != nil {
		return nil, err
	}
	memory, cpu, dataGB, err := avd.ValidateOptionsFor(spec.Kind, req.MemoryMB, req.CPU, req.DataPartitionGB)
	if err != nil {
		return nil, err
	}
	fps, fpsAdjusted, err := avd.ValidateFPSFor(spec.Kind, req.FPS)
	if err != nil {
		return nil, err
	}
	resolution, err := avd.ValidateDisplay(req.Resolution, req.Size)
	if err != nil {
		return nil, err
	}
	dpi := 0
	if req.DPI != nil {
		dpi = *req.DPI
	}
	if err := avd.ValidateDPI(dpi); err != nil {
		return nil, err
	}
	orientation := ""
	if req.Orientation != nil { // without one the shape of the size decides
		if orientation, err = avd.ValidateOrientation(*req.Orientation); err != nil {
			return nil, err
		}
	}
	// Reject a missing Linux Preview before preparing the instance. A
	// headless create never needs the optional Fishtank program.
	if spec.Setup == engine.SetupStock && !req.filesOnly {
		if missing := m.Root.MissingFor(string(spec.Kind)); len(missing) != 0 {
			return nil, m.Root.MissingErrorFor(string(spec.Kind), missing)
		}
	}
	// A root used by modavd alone has no mas-avd.json yet (AUTO-MAS writes it when the root is added).
	if _, err := m.Root.EnsureMetadata(); err != nil {
		return nil, err
	}
	// before any file is written: the setup boot would refuse these ports anyway (prepareLaunch)
	if err := m.Root.CheckPorts(); err != nil {
		return nil, err
	}
	insts, err := avd.List(m.Root)
	if err != nil {
		return nil, err
	}
	existing := map[int]bool{}
	for _, in := range insts {
		existing[in.Index] = true
	}

	var i int
	if req.Index != nil {
		i = *req.Index
		if !root.ValidIndex(i) {
			return nil, errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", i)
		}
		if existing[i] {
			if err := m.creationAttempt().RequireReady(i, "不能再新建"); err != nil {
				return nil, err
			}
			return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在", root.AvdName(i))
		}
	} else if i, err = m.allocator().NextIndexAt(existing, req.StorageDir); err != nil {
		return nil, err
	}
	index = i

	// Held from before the files exist until the setup is done: nobody else starts, changes or deletes the instance
	// meanwhile, and status tells "creating" from a create that was killed (createinit.go).
	var lock *host.FileLock
	if req.Reservation != nil {
		lock, err = req.Reservation.take(m.lockPath(i, "create"))
	} else {
		lock, err = m.creationAttempt().Begin(ctx, i)
	}
	if err != nil {
		return nil, err
	}
	defer func() {
		if lock != nil {
			lock.Unlock()
		}
	}()
	if req.Index != nil {
		// Another creator may have finished after List. Never describe its
		// still-active copy/restore as leftovers: acquiring its create lock
		// above refuses that race, and Get recognizes a completed copy.
		if left := provision.FilesOnDisk(m.Root, i); len(left) > 0 {
			if _, err := avd.Get(m.Root, i); err == nil {
				return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在", root.AvdName(i))
			}
			return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在，但不完整（只剩：%s），可能是上次删除或新建到一半",
				root.AvdName(i), strings.Join(left, "、")).
				WithAdvice(fmt.Sprintf("先用 modavd delete %d --yes 清掉这些残留再新建，或换一个编号", i))
		}
	}
	// not given (nil or empty) lets avd.Create pick: none where supported, encrypted elsewhere; an explicit
	// "encrypted" or "none" is taken as written
	dataEncryption := ""
	if req.DataEncryption != nil {
		dataEncryption = strings.TrimSpace(*req.DataEncryption)
	}
	dataEncryptionAuto := dataEncryption == ""
	in, err := avd.Create(m.Root, i, avd.CreateOptions{
		StorageDir:      req.StorageDir,
		RegisterStorage: m.registerStorage,
		Engine:          spec.Kind,
		StockInstaller:  req.StockInstaller,
		Title:           req.Title, MemoryMB: memory, CPU: cpu, DataPartitionGB: dataGB, DataDiskManual: manualDisk, FPS: fps, Resolution: resolution, Size: req.Size,
		DPI: dpi, Orientation: orientation, DataEncryption: dataEncryption, DataEncryptionAuto: dataEncryptionAuto,
		Creating: !req.filesOnly,
		Regional: regionalSettings,
	})
	if err != nil {
		return nil, err
	}
	disk := "自动扩盘"
	if manualDisk || spec.Kind != engine.Classic {
		disk = fmt.Sprintf("%d GB", dataGB)
		if spec.Kind != engine.Classic {
			disk += "（固定）"
		}
	}
	if fpsAdjusted {
		// ModAVD/ModAVD#286: not an error, so a tool that still writes another frame rate keeps creating instances
		m.Log.Warnf("实例 %d 的%s", i, avd.FPSAdjusted(*req.FPS, fps))
	}
	m.Log.Infof("已新建 ModAVD 实例 %d（内存 %d MB / %d 核 / 数据盘 %s / 帧率 %d）", i, memory, cpu, disk, fps)
	// the instance's settings file with every switch at its default (instsettings, ModAVD/ModAVD#491); a start writes
	// it as well when it is missing, so a failure here costs nothing
	if _, err := instsettings.EnsureTemplate(in.Dir, in.Engine); err != nil {
		m.Log.Warnf("实例 %d 没能写设置文件模板 %s，开机时再补: %v", i, instsettings.Path(in.Dir), err)
	}
	if !req.StockInstaller {
		if err := m.installerXService().PreferInstallerX(in); err != nil {
			m.Log.Warnf("实例 %d 使用安卓自带的应用安装器：没能选用 InstallerX（%v）", i, err)
		}
	}
	if spec.Kind == engine.Classic {
		if req.NoBridge {
			// recorded, so no start installs it (bridge.go)
			if err := m.setBridgeWanted(i, false); err != nil {
				m.Log.Warnf("实例 %d 没记下「不装执行桥」，开机时还是会装: %v", i, err)
			}
		} else if m.bridgeWanted(i, in.Config) {
			if err := writeBridgeMarker(m.Root, i); err != nil {
				// first boot writable; the setup below (or, for filesOnly, any start) installs the bridge (bridge.go)
				m.Log.Warnf("实例 %d 没放上执行桥的开机标记: %v", i, err)
			}
		}
	}
	if req.filesOnly {
		lock.Unlock()
		lock = nil
		info := m.instanceInfo(ctx, in, nil, nil)
		return &info, nil
	}
	setupLock := lock
	lock = nil // setupNew owns the create lock from here
	return m.setupNew(ctx, i, in.Config, req, setupLock)
}

// resumeCreate runs the setup again on an instance whose setup failed (or was killed), shutting down normally the
// emulator that setup left running first; its bridge setting is the one recorded at create.
func (m *Manager) resumeCreate(ctx context.Context, req CreateRequest) (*InstanceInfo, error) {
	if req.Index == nil {
		return nil, errs.New(errs.Usage, "--resume 要给实例编号")
	}
	i := *req.Index
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	// The setup of a next instance runs like a classic one (boot, initialize,
	// shutdown, ENGINE-DESIGN §7.17). requireBootableEngine runs strictEngine
	// first (an unknown or unclear engine is refused before anything runs),
	// then the preview mechanism's check (no engine is behind it now).
	if err := requireBootableEngine(in); err != nil {
		return nil, err
	}
	if err := m.overlayPendingError(i); err != nil {
		return nil, err
	}
	lock, err := m.creationAttempt().Begin(ctx, i)
	if err != nil {
		return nil, err
	}
	// a killed setup left its progress behind; from here status reads "creating" (our lock), so drop it before the
	// leftover shutdown below, or that shows the old percentage until the setup starts over
	m.removeCreateProgress(i)
	// with the lock in hand, a recorded "creating" is one that was killed (creation() would see our own lock)
	if state := m.creationAttempt().Recorded(i); state != creationFailed && state != creationCreating {
		lock.Unlock()
		return nil, errs.Newf(errs.Unsupported, "ModAVD 实例 %d 不是新建失败的实例，没有要重做的初始化", i).
			WithAdvice(fmt.Sprintf("直接 modavd start %d", i))
	}
	return m.setupNew(ctx, i, in.Config, req, lock)
}
