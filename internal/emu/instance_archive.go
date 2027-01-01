package emu

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/disk"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/emu/instancearchive"
	"modavd/internal/emu/sharedisk"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

type InstanceArchiveResult struct {
	Path     string       `json:"path"`
	Instance InstanceInfo `json:"instance"`
}

func instanceArchiveSupported(p root.Platform) bool {
	s, ok := engine.ForPlatform(p, engine.Next)
	return ok && s.Process == engine.WindowsNextProcess && s.Features.Clone
}
func archiveSpec() (engine.Spec, error) {
	if e := requireLifecycle(); e != nil {
		return engine.Spec{}, e
	}
	s, e := avd.NewInstanceSpec(engine.Next)
	if e != nil {
		return s, e
	}
	if s.Process != engine.WindowsNextProcess || !s.Features.Clone {
		return s, errs.New(errs.Unsupported, "实例归档只支持 Windows 打包版的新引擎")
	}
	return s, nil
}
func (m *Manager) archiveCodec(spec engine.Spec) (instancearchive.Codec, error) {
	img := root.NextSystemImageComponent()
	if !m.Root.EmulatorPresentFor(root.NextEngineName) {
		return instancearchive.Codec{}, errs.New(errs.PrecheckFailed, "请先补全新引擎和原版 Google Play 系统镜像")
	}
	if bad := img.UnpackedHashMismatch(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), ""); bad != "" {
		return instancearchive.Codec{}, errs.New(errs.PrecheckFailed, "本机的安卓系统镜像未通过校验").WithOutput(bad)
	}
	return instancearchive.Codec{Tool: m.runQemuImg, KeyBase: filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir, "encryptionkey.img"), KeyPin: img.UnpackedHashes["encryptionkey.img"], ImageID: img.SHA256}, nil
}
func archiveLocalPath(file string) (string, error) {
	reject := errs.New(errs.InvalidArgument, "请选择本地磁盘上的 .modavd 文件")
	if file == "" || !strings.EqualFold(filepath.Ext(file), ".modavd") || strings.HasPrefix(file, `\\`) || strings.HasPrefix(file, "//") {
		return "", reject
	}
	p, e := filepath.Abs(file)
	if e != nil {
		return "", e
	}
	if !instancearchive.LocalArchiveDir(p) {
		return "", reject
	}
	return p, nil
}

// Show progress per whole percent instead of refreshing the window for every mapped disk extent.
func archiveProgress(progress func(Progress), limit int) instancearchive.Progress {
	last := -1
	return func(done, total int64) {
		if progress == nil || total <= 0 {
			return
		}
		pct := int(done * int64(limit) / total)
		if pct != last {
			last = pct
			progress(Progress{Step: "archive", Message: "正在传输实例数据", Done: pct, Total: 100})
		}
	}
}
func archiveError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return errs.Wrap(errs.Canceled, err, "实例归档已取消")
	}
	if errors.Is(err, fs.ErrExist) {
		return errs.Wrap(errs.AlreadyExists, err, "目标已存在，没有覆盖")
	}
	return errs.WrapCause(errs.PrecheckFailed, err, "未能完成实例的导出或导入：%s")
}
func (m *Manager) ExportInstance(ctx context.Context, i int, file string, progress func(Progress)) (*InstanceArchiveResult, error) {
	spec, e := archiveSpec()
	if e != nil {
		return nil, e
	}
	p, e := archiveLocalPath(file)
	if e != nil {
		return nil, e
	}
	if !root.ValidIndex(i) {
		return nil, errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", i)
	}
	unlock, e := m.lockInstanceForDiskOp(i, "无法导出")
	if e != nil {
		return nil, e
	}
	defer unlock()
	if e = m.creationAttempt().RequireReady(i, "不能导出"); e != nil {
		return nil, e
	}
	if e = m.overlayPendingError(i); e != nil {
		return nil, e
	}
	if _, running, e := m.qemuOf(i); e != nil {
		return nil, e
	} else if running {
		return nil, errs.Newf(errs.Busy, "请先关闭实例 %d，再导出", i)
	}
	cfgLock, e := m.Root.LockInstanceConfig(i)
	if e != nil {
		return nil, e
	}
	in, settings, e := func() (*avd.Instance, instancearchive.Settings, error) {
		defer cfgLock.Unlock()
		var empty instancearchive.Settings
		in, e := m.instance(i)
		if e != nil {
			return nil, empty, e
		}
		meta, e := m.Root.ReadInstanceMeta(i)
		if e != nil {
			return nil, empty, e
		}
		k, known := engine.Of(meta)
		if !known || k != engine.Next || in.Config.Value("abi.type") != spec.GuestABI || !in.NextPlay() || in.Config.Value("target") != spec.TargetAPI || !strings.EqualFold(filepath.Clean(in.Config.Value("image.sysdir.1")), filepath.Clean(spec.ImageSysdir)) {
			return nil, empty, errs.New(errs.Unsupported, "只支持导出使用原版 Google Play 镜像的新引擎实例")
		}
		if e = sharedisk.RequirePrivate(i, filepath.Join(in.Dir, spec.DataDiskOverlay())); e != nil {
			return nil, empty, e
		}
		mode, e := hostlaunch.DataEncryptionMode(meta)
		if e != nil {
			return nil, empty, e
		}
		reg, e := avd.ReadIni(avd.IniPath(m.Root, i))
		if e != nil {
			return nil, empty, e
		}
		if !strings.EqualFold(filepath.Clean(reg.Value("path")), filepath.Clean(in.Dir)) {
			return nil, empty, errs.New(errs.PrecheckFailed, "实例登记路径与本机目录不一致，没有导出")
		}
		if !disk.TrustedNextGrowthDir(in.Dir, avd.Dir(m.Root, i)) {
			return nil, empty, errs.New(errs.PrecheckFailed, "实例目录不是普通目录")
		}
		if e = disk.CheckCompactRecovery(disk.CompactTempPath(in, spec)); e != nil {
			return nil, empty, e
		}
		for _, name := range []string{spec.DataDiskBacking(), spec.DataDiskOverlay(), "encryptionkey.img.qcow2"} {
			p := filepath.Join(in.Dir, name)
			st, e := os.Lstat(p)
			if e != nil {
				return nil, empty, e
			}
			if e = disk.CheckCompactOverlayLinks(p, st); e != nil {
				return nil, empty, e
			}
		}
		if strings.EqualFold(in.Config.Value("hw.sdCard"), "yes") || in.Config.Value("sdcard.path") != "" {
			return nil, empty, errs.New(errs.Unsupported, "此实例挂有额外的 SD 卡，不能按单数据盘导出")
		}
		mem, _ := in.MemoryMB()
		cpu, _ := in.CPU()
		size, _ := in.DataPartitionGB()
		settings := instancearchive.Settings{
			Title: in.Title, MemoryMB: mem, CPU: cpu, FPS: in.FPS(),
			Resolution: in.Resolution(), DPI: avd.DPIMeta(meta), Orientation: in.Orientation(),
			DataGB: size, Manual: !avd.DataDiskAutoMeta(meta), DataEncryption: mode,
			Initialized: contract.JSONTruthy(meta.Get("initialized")),
		}
		if settings.Resolution == 0 {
			w, h, _ := in.Display(settings.DPI)
			settings.Width, settings.Height = max(w, h), min(w, h)
		}
		_, e = avd.ConfigForArchivedInstance(i, spec, archiveOptions(settings))
		return in, settings, e
	}()
	if e != nil {
		return nil, e
	}
	codec, e := m.archiveCodec(spec)
	if e != nil {
		return nil, e
	}
	if e = codec.Write(ctx, in.Dir, p, settings, archiveProgress(progress, 99)); e != nil {
		return nil, archiveError(e)
	}
	return &InstanceArchiveResult{Path: p, Instance: m.instanceInfo(ctx, in, nil, nil)}, nil
}

func archiveOptions(s instancearchive.Settings) avd.CreateOptions {
	var size *avd.DisplaySize
	if s.Width != 0 || s.Height != 0 {
		size = &avd.DisplaySize{Width: s.Width, Height: s.Height}
	}
	return avd.CreateOptions{
		Engine: engine.Next, Title: s.Title, MemoryMB: s.MemoryMB, CPU: s.CPU, FPS: s.FPS,
		Resolution: s.Resolution, Size: size, DPI: s.DPI, Orientation: s.Orientation,
		DataPartitionGB: s.DataGB, DataDiskManual: s.Manual, DataEncryption: s.DataEncryption,
	}
}

func (m *Manager) ImportInstance(ctx context.Context, file, title string, progress func(Progress)) (*InstanceArchiveResult, error) {
	spec, e := archiveSpec()
	if e != nil {
		return nil, e
	}
	path, e := archiveLocalPath(file)
	if e != nil {
		return nil, e
	}
	codec, e := m.archiveCodec(spec)
	if e != nil {
		return nil, e
	}
	if _, e = filepath.Rel(m.Root.AvdHome(), codec.KeyBase); e != nil {
		return nil, errs.New(errs.Unsupported, "还原要求实例目录和原版系统镜像在同一磁盘")
	}
	a, e := codec.Open(path)
	if e != nil {
		return nil, archiveError(e)
	}
	defer a.Close()
	opt := archiveOptions(a.Manifest.Settings)
	if title != "" {
		opt.Title = title
	}
	cfg, e := avd.ConfigForArchivedInstance(0, spec, opt)
	if e != nil {
		return nil, e
	}
	if _, e = m.Root.EnsureMetadata(); e != nil {
		return nil, e
	}
	if _, e = m.Root.ReadMetadata(); e != nil {
		return nil, e
	}
	if e = os.MkdirAll(m.Root.AvdHome(), 0755); e != nil {
		return nil, e
	}
	dst, e := m.nextArchiveIndex()
	if e != nil {
		return nil, e
	}
	if title == "" {
		opt.Title, e = m.defaultArchiveTitle(opt.Title, dst)
		if e != nil {
			return nil, e
		}
	}
	lock, e := m.creationAttempt().Begin(ctx, dst)
	if e != nil {
		return nil, e
	}
	defer lock.Unlock()
	if m.Root.HasInstanceMeta(dst) {
		return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在", root.AvdName(dst))
	}
	if _, e = os.Lstat(avd.IniPath(m.Root, dst)); !errors.Is(e, os.ErrNotExist) {
		if e == nil {
			e = os.ErrExist
		}
		return nil, archiveError(e)
	}
	// Imports always restore to a new local slot. Never stage an archive
	// beside a previously registered external directory.
	if _, err := os.Lstat(m.Root.StorageRecord(dst)); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return nil, archiveError(err)
	}
	dir := m.Root.DefaultInstanceDir(dst)
	meta := archiveMetadata(opt, a.Manifest.Settings.Initialized)
	if e = ctx.Err(); e != nil {
		return nil, archiveError(e)
	}
	var in *avd.Instance
	e = instancearchive.Install(ctx, dir, func(stage string) error {
		return codec.Restore(ctx, a, stage, archiveProgress(progress, 84), func() {
			if progress != nil {
				progress(Progress{Step: "archive_rebuild", Message: "正在重建本机磁盘后备链", Done: 85, Total: 100})
			}
		})
	}, func() error {
		if err := avd.SaveNewSize(dir, opt); err != nil {
			return err
		}
		var regErr error
		in, regErr = avd.RegisterCopy(m.Root, dst, cfg, opt.Title, meta)
		return regErr
	})
	if e != nil {
		return nil, archiveError(e)
	}
	return &InstanceArchiveResult{Path: path, Instance: m.instanceInfo(ctx, in, nil, nil)}, nil
}

// Compare the names on the cards, including the emu-N default. Start any
// suffix at the slot the allocator picked, which the UI cannot predict.
func (m *Manager) defaultArchiveTitle(saved string, dst int) (string, error) {
	instances, err := avd.List(m.Root)
	if err != nil {
		return "", err
	}
	used := make(map[string]bool, len(instances))
	for _, in := range instances {
		name := strings.TrimSpace(in.Title)
		if name == "" || name == in.Name {
			name = fmt.Sprintf("emu-%d", in.Index)
		}
		used[name] = true
	}
	saved = strings.TrimSpace(saved)
	// Old archives store the AVD name as the title of an untitled instance.
	// A title actually shown on a card was explicitly chosen, even if it looks like mas_N.
	for i := 0; i <= root.MaxIndex; i++ {
		if saved == root.AvdName(i) && !used[saved] {
			saved = ""
			break
		}
	}
	if saved == "" {
		saved = fmt.Sprintf("emu-%d", dst)
		if !used[saved] {
			return "", nil // RegisterCopy supplies the new slot's default.
		}
	}
	name := saved
	for n := dst; used[name]; n++ {
		name = fmt.Sprintf("%s (%d)", saved, n)
	}
	return name, nil
}

// The allocator also excludes leftover .ini files and .avd directories on disk.
func (m *Manager) nextArchiveIndex() (int, error) {
	occupied := map[int]bool{}
	for i := 0; i <= root.MaxIndex; i++ {
		if m.Root.HasInstanceMeta(i) || instancearchive.StageOccupied(m.Root.DefaultInstanceDir(i)) {
			occupied[i] = true
		}
	}
	return m.allocator().NextIndex(occupied)
}

func archiveMetadata(opt avd.CreateOptions, initialized bool) *jsonord.Obj {
	meta := jsonord.NewObject().Obj()
	meta.Set(root.InstanceEngineKey, jsonord.NewString(string(engine.Next)))
	meta.Set("initialized", jsonord.NewBool(initialized))
	meta.Set("createdAt", jsonord.NewString(root.NowISO()))
	meta.Set("memoryMb", jsonord.NewInt(int64(opt.MemoryMB)))
	if opt.DPI != 0 {
		meta.Set(avd.DPIKey, jsonord.NewInt(int64(opt.DPI)))
	}
	if opt.DataDiskManual {
		meta.Set(avd.DataDiskModeKey, jsonord.NewString(avd.DataDiskManual))
	} else {
		meta.Set(avd.DataDiskModeKey, jsonord.NewString(avd.DataDiskAuto))
	}
	// the archive does not carry the sound mode
	meta.Set(avd.SoundKey, jsonord.NewString(string(avd.DefaultSound)))
	if opt.DataEncryption == avd.DataEncryptionNone {
		meta.Set(avd.DataEncryptionKey, jsonord.NewString(avd.DataEncryptionNone))
	}
	return meta
}
