package emu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/clonetree"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/emu/precheck"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/win"
)

type rootMoveDisk struct {
	image, base, stage, backup string
	baseInfo                   os.FileInfo
	fileInfo                   os.FileInfo
	imageInfo                  *emudisk.QemuImgInfoResult
}

var rootMoveRun = win.RunBoundInDir
var rootMoveReplace = host.ReplaceFileDurable

// PrepareRootMove prepares a stopped Next package while each original backing still exists.
// The user performs the actual rename only after this CLI returns and the Manager is closed.
func (m *Manager) PrepareRootMove(ctx context.Context, target string) (*RootMovePreparation, error) {
	target, err := checkRootMoveTarget(m.Root.Dir, target)
	if err != nil {
		return nil, err
	}
	if err := checkRootMoveSDK(m.Root); err != nil {
		return nil, err
	}
	if err := m.Root.CheckPorts(); err != nil {
		return nil, err
	}
	var unlocks []func()
	defer func() {
		for _, unlock := range slices.Backward(unlocks) {
			unlock()
		}
	}()
	for i := 0; i <= root.MaxIndex; i++ {
		if !root.ValidIndex(i) {
			continue
		}
		unlock, err := m.diskService().LockInstanceForCompact(i)
		if err != nil {
			return nil, err
		}
		unlocks = append(unlocks, unlock)
	}
	if err := m.rootMoveProcesses(false); err != nil {
		return nil, err
	}
	var ports []int
	for port := range m.Root.Ports().InstancePorts() {
		ports = append(ports, port)
	}
	if busy, err := host.BusyPorts(ports); err != nil {
		return nil, err
	} else if len(busy) != 0 {
		return nil, errs.New(errs.Busy, "还有实例端口在使用，请全部关机后再准备移动")
	}
	in, err := avd.List(m.Root)
	if err != nil {
		return nil, err
	}
	if len(in) == 0 {
		return nil, errs.New(errs.NotFound, "整包没有需要准备移动的实例")
	}
	// Do not report preparation for an entire root containing unrecognized instance files.
	known := make(map[string]bool, 2*len(in))
	for _, inst := range in {
		known[strings.ToLower(inst.Name+".ini")] = true
		known[strings.ToLower(inst.Name+".avd")] = true
	}
	entries, err := os.ReadDir(m.Root.AvdHome())
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := strings.ToLower(entry.Name())
		if strings.HasPrefix(name, "mas_") && (strings.HasSuffix(name, ".ini") || strings.HasSuffix(name, ".avd")) && !known[name] {
			return nil, errs.Newf(errs.PrecheckFailed, "发现未识别的实例文件 %s，未准备移动", entry.Name())
		}
	}
	var disks []rootMoveDisk
	for _, inst := range in {
		if !root.ValidIndex(inst.Index) {
			return nil, rootMoveUnknown(inst.Index)
		}
		lock, err := m.Root.LockInstanceConfig(inst.Index)
		if err != nil {
			return nil, err
		}
		unlocks = append(unlocks, lock.Unlock)
		if _, running, err := m.qemuOf(inst.Index); err != nil {
			return nil, err
		} else if running {
			return nil, errs.Newf(errs.Busy, "实例 %d 仍在运行，请全部关机后再准备移动", inst.Index)
		}
		if err := m.creationAttempt().RequireReady(inst.Index, "不能准备移动"); err != nil {
			return nil, err
		}
		if err := m.overlayPendingError(inst.Index); err != nil {
			return nil, err
		}
		inst, err = m.instance(inst.Index)
		if err != nil {
			return nil, err
		}
		d, err := m.planRootMoveDisk(ctx, inst)
		if err != nil {
			return nil, err
		}
		if d != nil {
			disks = append(disks, *d)
		}
	}
	if err := m.ADB.StopOwnedServers(ctx); err != nil {
		return nil, err
	}
	if err := m.rootMoveProcesses(true); err != nil {
		return nil, err
	}
	exe, err := m.Root.QemuImgExe()
	if err != nil {
		return nil, err
	}
	out := &RootMovePreparation{Source: m.Root.Dir, Target: target, Backups: []string{}}
	if err := stageRootMoveDisks(ctx, exe, disks, func(ctx context.Context, path string) (*emudisk.QemuImgInfoResult, error) {
		return m.qemuImgInfo(ctx, path)
	}); err != nil {
		return nil, errs.Wrap(errs.PrecheckFailed, err, fmt.Sprintf("整包移动准备失败：%v", err)).
			WithAdvice("不要移动目录，请保留原件和回退副本")
	}
	for _, d := range disks {
		rel, _ := filepath.Rel(m.Root.Dir, d.backup)
		out.Backups = append(out.Backups, rel)
	}
	return out, nil
}

// Check the stored path, not RuntimeSDK: an absolute path may point at this
// package's SDK now and still point at the old directory after the rename.
func checkRootMoveSDK(r *root.Root) error {
	v, err := r.ReadMetadata()
	if err != nil {
		return err
	}
	sdk := v.Obj().Get("sdkRoot")
	if sdk.Kind() == jsonord.Null {
		return nil
	}
	if s, ok := sdk.Str(); ok {
		s = root.PyStrip(s)
		if s == "" || strings.EqualFold(filepath.Clean(s), root.SDKDir) {
			return nil
		}
	}
	return errs.New(errs.PrecheckFailed, "准备移动整包时，mas-avd.json 的 sdkRoot 必须留空或设为相对路径 sdk")
}

func (m *Manager) rootMoveProcesses(includeADB bool) error {
	ps, err := host.ListProcesses()
	if err != nil {
		return err
	}
	for _, p := range ps {
		name := strings.ToLower(p.Name)
		if p.PID == uint32(os.Getpid()) ||
			!(strings.HasPrefix(name, "modavd") || strings.HasPrefix(name, "emulator") ||
				strings.HasPrefix(name, "qemu-") || includeADB && name == "adb.exe" || name == "fishtank.exe") {
			continue
		}
		path, err := p.ImagePath()
		if err != nil {
			continue // the instance port check also rejects a live guest we cannot safely identify
		}
		rel, err := filepath.Rel(m.Root.Dir, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return errs.Newf(errs.Busy, "%s 还在使用这个整包，请先完全退出管理器及相关工具", p.Name)
		}
	}
	return nil
}
func checkRootMoveTarget(src, target string) (string, error) {
	invalid := errs.New(errs.InvalidArgument, "请指定同一 NTFS 卷上尚不存在的整包目标目录")
	if !filepath.IsAbs(target) || !filepath.IsAbs(src) || strings.HasPrefix(filepath.VolumeName(target), `\\`) || !precheck.PathIsASCII(target) {
		return "", invalid
	}
	src, target = filepath.Clean(src), filepath.Clean(target)
	parent := filepath.Dir(target)
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return "", invalid
	}
	if rel, err := filepath.Rel(src, target); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", invalid
	}
	for _, path := range []string{src, parent} {
		real, err := filepath.EvalSymlinks(path)
		if err != nil || !strings.EqualFold(real, path) {
			return "", invalid
		}
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			return "", invalid
		}
	}
	volume, err := win.VolumeMountPath(src)
	if err != nil {
		return "", err
	}
	to, err := win.VolumeMountPath(parent)
	if err != nil {
		return "", err
	}
	fs, err := host.VolumeFileSystem(src)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(volume, to) || !strings.EqualFold(fs, "NTFS") {
		return "", invalid
	}
	return target, nil
}

func rootMoveUnknown(i int) error {
	return errs.Newf(errs.PrecheckFailed, "实例 %d 不符合整包移动条件，请保留原目录和磁盘文件", i).
		WithAdvice("只支持包内标准镜像、已初始化的新引擎实例；若已改名且原文件仍在，请先恢复原目录")
}

func (m *Manager) planRootMoveDisk(ctx context.Context, inst *avd.Instance) (*rootMoveDisk, error) {
	bad := rootMoveUnknown(inst.Index)
	spec, err := strictEngine(inst)
	if err != nil || spec.Kind != engine.Next || len(spec.SharedOverlays) != 1 ||
		!emuboot.Initialized(m.Root, inst.Index) ||
		inst.Config.Value("sdcard.path") != "" ||
		!strings.EqualFold(filepath.Clean(inst.Config.Value("image.sysdir.1")), filepath.Clean(spec.ImageSysdir)) {
		return nil, bad
	}
	for _, p := range []string{avd.IniPath(m.Root, inst.Index), avd.ConfigPath(m.Root, inst.Index)} {
		if f, err := os.Lstat(p); err != nil || !f.Mode().IsRegular() {
			return nil, bad
		}
	}
	reg, err := avd.ReadIni(avd.IniPath(m.Root, inst.Index))
	if err != nil || !filepath.IsAbs(reg.Value("path")) ||
		!strings.EqualFold(filepath.Clean(reg.Value("path")), inst.Dir) ||
		!strings.EqualFold(filepath.Clean(reg.Value("path.rel")), filepath.Join(root.AvdDir, inst.Name+".avd")) {
		return nil, bad
	}
	imageDir := filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir)
	for _, dir := range []string{inst.Dir, imageDir} {
		if real, err := filepath.EvalSymlinks(dir); err != nil || !strings.EqualFold(real, dir) {
			return nil, bad
		}
	}

	// The normal data disk already uses a local relative base. Do not touch it.
	data := filepath.Join(inst.Dir, spec.DataDiskOverlay())
	info, err := m.qemuImgInfo(ctx, data)
	if err != nil {
		return nil, err
	}
	if info.Format != "qcow2" || info.BackingFilenameFmt != "raw" ||
		filepath.IsAbs(info.BackingFilename) || filepath.Clean(info.BackingFilename) != spec.DataDisk[0] {
		return nil, bad
	}
	if f, err := os.Lstat(filepath.Join(inst.Dir, spec.DataDisk[0])); err != nil || !f.Mode().IsRegular() {
		return nil, bad
	}
	layer := spec.SharedOverlays[0]
	image := filepath.Join(inst.Dir, layer.Name)
	base := filepath.Join(imageDir, strings.TrimSuffix(layer.Name, ".qcow2"))
	for _, path := range []string{data, image, base} {
		if f, err := os.Lstat(path); err != nil || !f.Mode().IsRegular() {
			return nil, bad
		}
	}
	info, err = m.qemuImgInfo(ctx, image)
	if err != nil {
		return nil, err
	}
	imageStat, err := os.Stat(image)
	if err != nil {
		return nil, err
	}
	baseStat, err := os.Stat(base)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(inst.Dir, base)
	if err != nil || info.Format != "qcow2" || info.BackingFilenameFmt != "raw" ||
		info.VirtualSize <= 0 || len(info.Snapshots) != 0 {
		return nil, bad
	}
	if !filepath.IsAbs(info.BackingFilename) {
		if strings.EqualFold(filepath.Clean(info.BackingFilename), rel) {
			return nil, nil // already prepared, or created with the supported relative form
		}
		return nil, bad
	}
	saved, err := os.Stat(info.BackingFilename)
	if err != nil || !os.SameFile(baseStat, saved) {
		return nil, bad
	}
	return &rootMoveDisk{image: image, base: base, fileInfo: imageStat, baseInfo: baseStat, imageInfo: info}, nil
}

// Stage every layer before publishing any. The work and backups stay alongside
// their original; even an interruption between commits leaves both forms usable at the old root.
func stageRootMoveDisks(ctx context.Context, exe string, disks []rootMoveDisk,
	info func(context.Context, string) (*emudisk.QemuImgInfoResult, error)) (err error) {
	var bases []*os.File
	var committed int
	defer func() {
		if err != nil {
			for i := committed - 1; i >= 0; i-- {
				if e := rootMoveReplace(disks[i].backup, disks[i].image); e != nil {
					err = errors.Join(err, fmt.Errorf("rollback %s: %w", disks[i].backup, e))
				}
			}
		}
		for i, d := range disks {
			if d.stage != "" {
				_ = os.Remove(d.stage)
			}
			if err != nil && i >= committed && d.backup != "" {
				_ = os.Remove(d.backup)
			}
		}
		for _, base := range bases {
			base.Close()
		}
	}()
	for i := range disks {
		d := &disks[i]
		base, err := host.OpenStableRead(d.base)
		if err != nil {
			return err
		}
		bases = append(bases, base)
		fi, err := base.Stat()
		if err != nil || !os.SameFile(fi, d.baseInfo) {
			return errs.New(errs.PrecheckFailed, "准备期间原磁盘文件发生变化，已停止移动准备")
		}
		if err := d.stageCopy(ctx, exe, info); err != nil {
			return err
		}
	}
	for _, d := range disks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if fi, err := os.Stat(d.image); err != nil || !os.SameFile(fi, d.fileInfo) ||
			fi.Size() != d.fileInfo.Size() || !fi.ModTime().Equal(d.fileInfo.ModTime()) {
			return errs.New(errs.PrecheckFailed, "准备期间原磁盘文件发生变化，已停止移动准备")
		}
		if err := rootMoveReplace(d.stage, d.image); err != nil {
			return err
		}
		committed++
	}
	return nil
}

func (d *rootMoveDisk) stageCopy(ctx context.Context, exe string,
	info func(context.Context, string) (*emudisk.QemuImgInfoResult, error)) error {
	dir := filepath.Dir(d.image)
	src, err := host.OpenStableRead(d.image)
	if err != nil {
		return err
	}
	defer src.Close()
	if fi, err := src.Stat(); err != nil || !os.SameFile(fi, d.fileInfo) ||
		fi.Size() != d.fileInfo.Size() || !fi.ModTime().Equal(d.fileInfo.ModTime()) {
		return errs.New(errs.PrecheckFailed, "准备期间原磁盘文件发生变化，已停止移动准备")
	}
	stage, err := os.CreateTemp(dir, ".modavd-root-move-*.tmp")
	if err != nil {
		return err
	}
	d.stage = stage.Name()
	defer stage.Close()
	backup, err := os.CreateTemp(dir, clonetree.RootMoveBackupPrefix+"*.bak")
	if err != nil {
		return err
	}
	d.backup = backup.Name()
	defer backup.Close()
	if _, err := io.Copy(io.MultiWriter(stage, backup), src); err != nil {
		return err
	}
	for _, f := range []*os.File{stage, backup} {
		if err := f.Sync(); err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	rel, err := filepath.Rel(dir, d.base)
	if err != nil {
		return err
	}
	bounded, cancel := emudisk.QemuImgContext(ctx, 2*time.Minute)
	defer cancel()
	so, se, state, err := rootMoveRun(bounded, exe, dir, "rebase", "-f", "qcow2", "-F", "raw", "-b",
		filepath.ToSlash(rel), filepath.Base(d.stage))
	if err != nil {
		return err
	}
	if state == nil || !state.Success() {
		return errs.Newf(errs.PrecheckFailed, "无法在副本上准备磁盘路径：%s", emudisk.QemuImgFail(so, se))
	}
	got, err := info(ctx, d.stage)
	if err != nil {
		return err
	}
	if got.Format != "qcow2" || got.BackingFilenameFmt != "raw" || filepath.IsAbs(got.BackingFilename) ||
		filepath.Clean(got.BackingFilename) != rel || got.VirtualSize != d.imageInfo.VirtualSize {
		return errs.New(errs.PrecheckFailed, "磁盘副本的后备路径验证失败，未应用移动准备")
	}
	return emudisk.SyncFile(d.stage)
}
