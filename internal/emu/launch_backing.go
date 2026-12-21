package emu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// Next may replace the key overlay when its recorded backing is missing.
// Check it before clearing boot markers or changing the AVD registration.
func (m *Manager) prepareNextKeyDisk(ctx context.Context, in *avd.Instance, spec engine.Spec, afterCreate bool) error {
	for _, layer := range spec.SharedOverlays {
		if !layer.CheckBacking {
			continue
		}
		name := strings.TrimSuffix(layer.Name, ".qcow2")
		key := emudisk.KeyOverlay{
			Path:   filepath.Join(in.Dir, layer.Name),
			Base:   filepath.Join(m.Root.RuntimeSDK(), in.Config.Value("image.sysdir.1"), name),
			SHA256: root.NextSystemImageComponent().UnpackedHashes[name],
			Run:    m.runQemuImg,
		}
		if err := m.prepareKeyOverlay(ctx, in, spec, key, afterCreate); err != nil {
			if ctx.Err() != nil {
				return ctxErr(ctx)
			}
			if afterCreate {
				return err
			}
			return errs.Wrap(errs.PrecheckFailed, err, fmt.Sprintf("实例 %d 的磁盘检查未通过，已停止开机以保留原文件：%v", in.Index, err)).
				WithAdvice("请确认整个 ModAVD 文件夹和原系统镜像都已移到新位置。不要删除实例磁盘，缺少原盘时请从完整备份恢复")
		}
	}
	return nil
}

func (m *Manager) prepareKeyOverlay(ctx context.Context, in *avd.Instance, spec engine.Spec, key emudisk.KeyOverlay, afterCreate bool) error {
	file, err := os.Lstat(key.Path)
	if errors.Is(err, os.ErrNotExist) {
		_, dataErr := os.Lstat(filepath.Join(in.Dir, spec.DataDiskOverlay()))
		if !emuboot.Initialized(m.Root, in.Index) && errors.Is(dataErr, os.ErrNotExist) {
			return nil // first boot
		}
		if _, baseErr := os.Lstat(key.Base); !in.NextPlay() && errors.Is(baseErr, os.ErrNotExist) {
			return nil // an older system image without a key disk
		}
		return errs.Newf(errs.PrecheckFailed, "缺少实例文件 %s", filepath.Base(key.Path))
	}
	if err != nil {
		return err
	}
	if !file.Mode().IsRegular() {
		return errs.Newf(errs.PrecheckFailed, "%s 不是普通文件", key.Path)
	}
	info, err := key.Info(ctx, key.Path)
	if err != nil {
		return err
	}
	base, err := os.Stat(key.Base)
	if errors.Is(err, os.ErrNotExist) {
		return errs.Newf(errs.PrecheckFailed, "缺少后备镜像 %s", key.Base)
	}
	if err != nil {
		return err
	}
	if !base.Mode().IsRegular() || info.BackingFilename == "" {
		return errs.Newf(errs.PrecheckFailed, "%s 没有可用的后备镜像", key.Path)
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
				return errs.Newf(errs.PrecheckFailed, "缺少后备镜像 %s", old)
			}
			return err
		}
		same = err == nil && os.SameFile(prev, base)
	}
	regPath := avd.IniPath(m.Root, in.Index)
	if !avd.ManagedPathEqual(in.Dir, m.Root.DefaultInstanceDir(in.Index)) {
		dir, err := m.Root.ResolveInstanceDir(in.Index)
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
		if err != nil || avd.MovedRoot(m.Root, in.Index, reg) == "" {
			return err
		}
		// The path is relative, but an incomplete move could have left
		// the data disk behind or substituted a different raw image.
	}

	// Only a matching pair of managed paths identifies the original package.
	// Never rebind a custom disk, an existing second copy, or an external SDK.
	bad := errs.Newf(errs.PrecheckFailed, "无法确认 %s 和 %s 来自同一整包", key.Path, key.Base)
	if (!absolute && !same) || !in.NextPlay() || !emuboot.Initialized(m.Root, in.Index) ||
		!avd.ManagedPathEqual(in.Config.Value("image.sysdir.1"), spec.ImageSysdir) ||
		in.Config.Value("sdcard.path") != "" || !avd.ManagedPathEqual(m.Root.RuntimeSDK(), m.Root.SDK()) {
		return bad
	}
	lock, err := m.Root.LockInstanceConfig(in.Index)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	meta, err := m.Root.ReadMetadata()
	if err != nil {
		return err
	}
	if sdk := meta.Obj().Get("sdkRoot"); sdk.Kind() != jsonord.Null {
		s, ok := sdk.Str()
		if !ok || root.PyStrip(s) != "" && !avd.ManagedPathEqual(root.PyStrip(s), root.SDKDir) {
			return bad
		}
	}
	config := avd.ConfigPath(m.Root, in.Index)
	data := filepath.Join(in.Dir, spec.DataDiskOverlay())
	for _, path := range []string{regPath, config, data, filepath.Join(in.Dir, spec.DataDiskBacking()), key.Path, key.Base} {
		if err := checkMoveFile(m.Root.Dir, path); err != nil {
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
		former := avd.MovedRoot(m.Root, in.Index, reg)
		if current {
			former = lastBootRoot(m.Root, in)
		}
		if former == "" || !avd.ManagedPathEqual(old, filepath.Join(former, root.SDKDir, spec.ImageSysdir, filepath.Base(key.Base))) {
			return bad
		}
		if _, err := os.Lstat(old); !errors.Is(err, os.ErrNotExist) {
			return bad
		}
	} else if avd.MovedRoot(m.Root, in.Index, reg) == "" {
		return bad
	}
	dataInfo, err := key.Info(ctx, data)
	if err != nil {
		return err
	}
	if dataInfo.Format != "qcow2" || dataInfo.BackingFilenameFmt != "raw" || dataInfo.BackingFilename != spec.DataDiskBacking() {
		return errs.Newf(errs.PrecheckFailed, "数据盘 %s 没有引用实例内的 %s", filepath.Base(data), spec.DataDiskBacking())
	}
	backup, err := key.Prepare(ctx, info, !afterCreate)
	if err != nil {
		return err
	}
	if backup != "" {
		m.Log.Infof("实例 %d 已核对并修正密钥盘的后备路径，原盘副本保存在 %s", in.Index, backup)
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
		return errs.Newf(errs.PrecheckFailed, "%s 不在 ModAVD 根目录内", path)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for i, name := range parts {
		dir = filepath.Join(dir, name)
		st, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return errs.Newf(errs.PrecheckFailed, "缺少实例文件 %s", rel)
		}
		if err != nil {
			return err
		}
		if i+1 == len(parts) && !st.Mode().IsRegular() || i+1 < len(parts) && !st.IsDir() {
			return errs.Newf(errs.PrecheckFailed, "%s 不是普通文件或目录", dir)
		}
	}
	return nil
}
