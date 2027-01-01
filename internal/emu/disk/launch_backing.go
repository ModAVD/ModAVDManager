package disk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// PrepareKeyOverlay checks the backing chain and repairs a verified package
// move. The caller holds the instance start or create lock throughout.
func (s *Service) PrepareKeyOverlay(ctx context.Context, in *avd.Instance, spec engine.Spec, key KeyOverlay, afterCreate bool) error {
	file, err := os.Lstat(key.Path)
	if errors.Is(err, os.ErrNotExist) {
		_, dataErr := os.Lstat(filepath.Join(in.Dir, spec.DataDiskOverlay()))
		if !s.Initialized(in.Index) && errors.Is(dataErr, os.ErrNotExist) {
			return nil // first boot
		}
		if _, baseErr := os.Lstat(key.Base); !in.NextPlay() && errors.Is(baseErr, os.ErrNotExist) {
			return nil // an older system image without a key disk
		}
		return errs.New(errs.PrecheckFailed, "实例缺少开机所需的系统文件").WithOutput(key.Path)
	}
	if err != nil {
		return err
	}
	if !file.Mode().IsRegular() {
		return errs.New(errs.PrecheckFailed, "实例的一个系统文件不是普通文件，不能开机").WithOutput(key.Path)
	}
	info, err := key.Info(ctx, key.Path)
	if err != nil {
		return err
	}
	base, err := os.Stat(key.Base)
	if errors.Is(err, os.ErrNotExist) {
		return errs.New(errs.PrecheckFailed, "缺少实例开机所需的原版系统文件").WithOutput(key.Base)
	}
	if err != nil {
		return err
	}
	if !base.Mode().IsRegular() || info.BackingFilename == "" {
		return errs.New(errs.PrecheckFailed, "实例找不到可用的原版系统文件，不能开机").WithOutput(key.Path)
	}
	old := filepath.Clean(info.BackingFilename)
	absolute := filepath.IsAbs(old)
	if !absolute {
		old = filepath.Join(in.Dir, old)
	}
	same := avd.ManagedPathEqual(old, key.Base)
	if !same {
		prev, err := os.Stat(old)
		// Linux can verify aliases but cannot safely rebase a missing
		// backing file. Stop before the AVD registration is rewritten.
		if err != nil && root.CurrentPlatform().Linux() {
			if errors.Is(err, os.ErrNotExist) {
				return errs.New(errs.PrecheckFailed, "缺少实例开机所需的原版系统文件").WithOutput(old)
			}
			return err
		}
		same = err == nil && os.SameFile(prev, base)
	}
	regPath := avd.IniPath(s.Root, in.Index)
	if !avd.ManagedPathEqual(in.Dir, s.Root.DefaultInstanceDir(in.Index)) {
		dir, err := s.Root.ResolveInstanceDir(in.Index)
		if err != nil {
			return err
		}
		if !same || dir != in.Dir || !avd.ManagedPathEqual(in.Config.Value("image.sysdir.1"), spec.ImageSysdir) {
			return errs.Newf(errs.PrecheckFailed, "实例 %d 的密钥盘没有引用当前系统镜像", in.Index)
		}
		return key.CheckExternal(ctx, info)
	}
	if same && (!afterCreate || !absolute) {
		if absolute || !in.NextPlay() {
			return nil
		}
		reg, err := avd.ReadIni(regPath)
		if err != nil || avd.MovedRoot(s.Root, in.Index, reg) == "" {
			return err
		}
		// The path is relative, but an incomplete move could have left
		// the data disk behind or substituted a different raw image.
	}

	// Only a matching pair of managed paths identifies the original package.
	// Never rebind a custom disk, an existing second copy, or an external SDK.
	bad := errs.New(errs.PrecheckFailed, "无法确认实例磁盘与原版系统镜像来自同一整包").WithOutput(key.Path + "\n" + key.Base)
	if (!absolute && !same) || !in.NextPlay() || !s.Initialized(in.Index) ||
		!avd.ManagedPathEqual(in.Config.Value("image.sysdir.1"), spec.ImageSysdir) ||
		in.Config.Value("sdcard.path") != "" || !avd.ManagedPathEqual(s.Root.RuntimeSDK(), s.Root.SDK()) {
		return bad
	}
	lock, err := s.Root.LockInstanceConfig(in.Index)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	meta, err := s.Root.ReadMetadata()
	if err != nil {
		return err
	}
	if sdk := meta.Obj().Get("sdkRoot"); sdk.Kind() != jsonord.Null {
		s, ok := sdk.Str()
		if !ok || root.PyStrip(s) != "" && !avd.ManagedPathEqual(root.PyStrip(s), root.SDKDir) {
			return bad
		}
	}
	config := avd.ConfigPath(s.Root, in.Index)
	data := filepath.Join(in.Dir, spec.DataDiskOverlay())
	for _, path := range []string{regPath, config, data, filepath.Join(in.Dir, spec.DataDiskBacking()), key.Path, key.Base} {
		if err := checkMoveFile(s.Root.Dir, path); err != nil {
			return err
		}
	}
	reg, err := avd.ReadIni(regPath)
	if err != nil {
		return err
	}
	current := avd.ManagedPathEqual(reg.Value("path"), in.Dir) &&
		avd.ManagedPathEqual(reg.Value("path.rel"), filepath.Join(root.AvdDir, in.Name+".avd"))
	if afterCreate {
		if !same || !current {
			return bad
		}
	} else if absolute {
		former := avd.MovedRoot(s.Root, in.Index, reg)
		if current {
			former = lastBootRoot(s.Root, in)
		}
		if former == "" || !avd.ManagedPathEqual(old, filepath.Join(former, root.SDKDir, spec.ImageSysdir, filepath.Base(key.Base))) {
			return bad
		}
		if _, err := os.Lstat(old); !errors.Is(err, os.ErrNotExist) {
			return bad
		}
	} else if avd.MovedRoot(s.Root, in.Index, reg) == "" {
		return bad
	}
	dataInfo, err := key.Info(ctx, data)
	if err != nil {
		return err
	}
	// Recheck the exact reference under the launch lock before rebasing the
	// key. Creation still requires a local raw disk. Keep the local file check
	// above even when shared, since detaching will need that seed.
	name, format := spec.DataDiskBacking(), "raw"
	if !afterCreate {
		name, format, err = s.nextBacking(data, spec)
		if err != nil {
			return err
		}
	}
	if dataInfo.Format != "qcow2" || dataInfo.BackingFilenameFmt != format || dataInfo.BackingFilename != name {
		return errs.New(errs.PrecheckFailed, "无法确认数据盘正在使用预期的后备磁盘").WithOutput(data + "\n" + name)
	}
	backup, err := key.Prepare(ctx, info, !afterCreate)
	if err != nil {
		return err
	}
	if backup != "" {
		s.log().Infof("实例 %d 已核对并修正密钥盘的后备路径，原盘副本保存在 %s", in.Index, backup)
	}
	return nil
}

// An owner may already have fixed path= by hand. Only the previous launcher's
// matching AVD and SDK directories can then corroborate the stale disk header.
func lastBootRoot(r *root.Root, in *avd.Instance) string {
	path := filepath.Join(in.Dir, "hardware-qemu.ini")
	if checkMoveFile(r.Dir, path) != nil {
		return ""
	}
	hw, err := avd.ReadIni(path)
	if err != nil || hw.Value("avd.id") != in.Name {
		return ""
	}
	home := filepath.Clean(hw.Value("android.avd.home"))
	former := filepath.Dir(home)
	if !filepath.IsAbs(home) || !avd.ManagedPathEqual(filepath.Base(home), root.AvdDir) ||
		!avd.ManagedPathEqual(hw.Value("android.sdk.root"), filepath.Join(former, root.SDKDir)) {
		return ""
	}
	if _, err := os.Lstat(filepath.Join(home, in.Name+".avd")); !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return former
}

// Check every component below the package root without following redirects.
func checkMoveFile(dir, path string) error {
	rel, err := filepath.Rel(dir, path)
	if err != nil || !filepath.IsLocal(rel) {
		return errs.New(errs.PrecheckFailed, "实例文件不在 ModAVD 文件夹内").WithOutput(path)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for i, name := range parts {
		dir = filepath.Join(dir, name)
		st, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return errs.New(errs.PrecheckFailed, "缺少迁移实例所需的文件").WithOutput(rel)
		}
		if err != nil {
			return err
		}
		if i+1 == len(parts) && !st.Mode().IsRegular() || i+1 < len(parts) && !st.IsDir() {
			return errs.New(errs.PrecheckFailed, "迁移所需的实例文件或文件夹类型不符").WithOutput(dir)
		}
	}
	return nil
}
