package ksu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
)

const (
	kernelSUMetaKey      = "kernelsu"
	kernelSUOwnedKey     = "kernelsuManagedData"
	kernelSUMetaPurgeKey = "kernelsuMetaPurgePending"
	kernelSURamdiskName  = "modavd-ramdisk.img"
	kernelSUGuestTmpDir  = "/data/local/tmp/modavd-ksu"
	kernelSUPushTimeout  = 3 * time.Minute
	kernelSUCmdTimeout   = 3 * time.Minute
	kernelSUAppPackage   = "me.weishu.kernelsu"
	RamdiskName          = kernelSURamdiskName
)

// Values of errs.Reason on KernelSU refusals.
const (
	KernelSUReasonFiles        = "kernelsu_files_missing"
	KernelSUReasonNotInstalled = "kernelsu_not_installed"
	KernelSUReasonUnsupported  = "unsupported_guest"
)

// ksuBool decodes ksud module list booleans which may be JSON strings ("true"/"false") or JSON booleans.
type ksuBool bool

func (b *ksuBool) UnmarshalJSON(data []byte) error {
	var rawBool bool
	if err := json.Unmarshal(data, &rawBool); err == nil {
		*b = ksuBool(rawBool)
		return nil
	}
	var rawStr string
	if err := json.Unmarshal(data, &rawStr); err == nil {
		s := strings.ToLower(strings.TrimSpace(rawStr))
		*b = ksuBool(s == "true" || s == "1")
		return nil
	}
	*b = false
	return nil
}

// KernelSUModule is one installed module returned by `ksud module list`.
type KernelSUModule struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	VersionCode string `json:"versionCode,omitempty"`
	Author      string `json:"author,omitempty"`
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
	Update      bool   `json:"update,omitempty"`
	Remove      bool   `json:"remove,omitempty"`
	Metamodule  bool   `json:"metamodule,omitempty"`
}

type rawKSUModule struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Version     string  `json:"version"`
	VersionCode string  `json:"versionCode"`
	Author      string  `json:"author"`
	Description string  `json:"description"`
	Enabled     ksuBool `json:"enabled"`
	Update      ksuBool `json:"update"`
	Remove      ksuBool `json:"remove"`
	Metamodule  ksuBool `json:"metamodule"`
}

// KernelSUResult is the result of `modavd ksu <i> install|uninstall|status`.
type KernelSUResult struct {
	Index          int              `json:"index"`
	Action         string           `json:"action"`
	State          string           `json:"state"` // installed / absent / partial
	Installed      bool             `json:"installed"`
	Version        string           `json:"version,omitempty"`
	RamdiskPatched bool             `json:"ramdisk_patched"`
	Modules        []KernelSUModule `json:"modules"`
	Restarted      bool             `json:"restarted"`
	Stopped        bool             `json:"stopped"`
	Warnings       []string         `json:"warnings"`
}

// KernelSUModuleInstallResult is the result of `modavd ksu <i> module install`.
type KernelSUModuleInstallResult struct {
	Index     int                          `json:"index"`
	Installed []kernelsu.ModuleArchiveMeta `json:"installed"`
	Modules   []KernelSUModule             `json:"modules"`
	Restarted bool                         `json:"restarted"`
	Stopped   bool                         `json:"stopped"`
	Warnings  []string                     `json:"warnings"`
}

// KernelSUModuleRemoveResult is the result of `modavd ksu <i> module remove`.
type KernelSUModuleRemoveResult struct {
	Index     int              `json:"index"`
	ID        string           `json:"id"`
	Modules   []KernelSUModule `json:"modules"`
	Restarted bool             `json:"restarted"`
	Stopped   bool             `json:"stopped"`
	Warnings  []string         `json:"warnings"`
}

// RamdiskPath is the instance's patched KernelSU ramdisk path.
func RamdiskPath(r *root.Root, i int) string {
	return filepath.Join(avd.Dir(r, i), kernelSURamdiskName)
}

func (s Service) KernelSULaunchArgsFor(in *avd.Instance) []string {
	i := in.Index
	if !Record(s.Root.InstanceMeta(i)) {
		return nil
	}
	path := RamdiskPath(s.Root, i)
	if err := s.checkKernelSUProof(in, path); err != nil {
		s.Log.Warnf("实例 %d 的 KernelSU 启动文件未通过校验，本次使用原版启动文件", i)
		s.Log.Infof("%s", errs.LogText(err))
		return nil
	}
	return []string{"-ramdisk", path}
}

func (s Service) KernelSUDir() string {
	return filepath.Join(s.Root.RuntimeSDK(), root.KernelSUDir)
}

func (s Service) KernelSUImageDir(in *avd.Instance) string {
	sysdir := filepath.Clean(in.Config.Value("image.sysdir.1"))
	if filepath.IsAbs(sysdir) {
		return sysdir
	}
	return filepath.Join(s.Root.RuntimeSDK(), sysdir)
}

func Record(meta *jsonord.Obj) bool {
	if meta == nil {
		return false
	}
	b, ok := meta.Get(kernelSUMetaKey).BoolVal()
	return ok && b
}

func (s Service) setKernelSUWanted(i int, on bool) error {
	return s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(kernelSUMetaKey, jsonord.NewBool(on))
		return nil
	})
}

func OwnsData(meta *jsonord.Obj) bool {
	if meta == nil {
		return false
	}
	b, ok := meta.Get(kernelSUOwnedKey).BoolVal()
	return ok && b
}

func MetaPurgePending(meta *jsonord.Obj) bool {
	if meta == nil {
		return false
	}
	b, ok := meta.Get(kernelSUMetaPurgeKey).BoolVal()
	return ok && b
}

func HasGuestData(meta *jsonord.Obj) bool {
	return OwnsData(meta) || MetaPurgePending(meta)
}

func (s Service) setKernelSUCleanupState(i int, owned, metaPending bool) error {
	return s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(kernelSUOwnedKey, jsonord.NewBool(owned))
		if metaPending {
			meta.Set(kernelSUMetaPurgeKey, jsonord.NewBool(true))
		} else {
			meta.Delete(kernelSUMetaPurgeKey)
		}
		return nil
	})
}

func (s Service) kernelSUReady(in *avd.Instance) error {
	kernel := filepath.Join(s.KernelSUImageDir(in), "kernel-ranchu")
	if err := s.FilesReady(s.KernelSUDir(), kernel); err != nil {
		e := errs.New(errs.NotReady, "KernelSU 组件缺失或未通过校验").WithOutput(fmt.Sprintf("%s: %v", s.KernelSUDir(), err)).
			WithAdvice("先在管理器的「组件」里导入 KernelSU 组件文件，或运行 modavd components import-ksu <文件或文件夹>")
		return errs.WithDetail(e, errs.Reason, KernelSUReasonFiles)
	}
	return nil
}

// KernelSUCheck validates preconditions for KernelSU operations without locking or booting.
func (s Service) KernelSUCheck(i int, action string) error {
	_, err := s.kernelSUCheck(i, action)
	return err
}

func (s Service) kernelSUCheck(i int, action string) (*avd.Instance, error) {
	if err := s.RequireWindows(); err != nil {
		return nil, err
	}
	switch action {
	case "install", "uninstall", "status", "modules", "module-install", "module-remove":
	default:
		return nil, errs.Newf(errs.Usage, "不支持的 KernelSU 操作「%s」", action)
	}
	in, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	if err := s.CheckEngine(in); err != nil {
		return nil, err
	}
	if err := s.RequireCreationReady(i, "不能操作 KernelSU"); err != nil {
		return nil, err
	}
	if !s.BridgeGuestSupported(in.Config) {
		return nil, errs.WithDetail(errs.New(errs.Unsupported, "采用 ARM64 架构的安卓实例不支持 KernelSU"),
			errs.Reason, KernelSUReasonUnsupported)
	}
	if action == "install" {
		if err := s.kernelSUReady(in); err != nil {
			return nil, err
		}
	}
	if action == "module-install" || action == "module-remove" {
		if !Record(s.Root.InstanceMeta(i)) || s.checkKernelSUProof(in, RamdiskPath(s.Root, i)) != nil {
			e := errs.Newf(errs.NotReady, "实例 %d 还没有启用 KernelSU", i).
				WithAdvice(fmt.Sprintf("先运行 modavd ksu %d install 启用 KernelSU，再导入模块", i))
			return nil, errs.WithDetail(e, errs.Reason, KernelSUReasonNotInstalled)
		}
	}
	return in, nil
}

// KernelSU installs, uninstalls or checks KernelSU on instance i.
func (s Service) KernelSU(ctx context.Context, i int, action string, purge bool) (*KernelSUResult, error) {
	if action != "install" && action != "uninstall" && action != "status" {
		return nil, errs.Newf(errs.Usage, "只能是 install、uninstall 或 status，收到「%s」", action)
	}
	in, err := s.kernelSUCheck(i, action)
	if err != nil {
		return nil, err
	}
	unlock, err := s.LockBridgeOperation(i)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if action != "status" {
		if err := s.OverlayPendingError(i); err != nil {
			return nil, err
		}
	}

	ramdisk := RamdiskPath(s.Root, i)
	res := &KernelSUResult{
		Index:          i,
		Action:         action,
		RamdiskPatched: contract.RegularFile(ramdisk),
		Modules:        []KernelSUModule{},
		Warnings:       []string{},
	}
	p, wasRunning, err := s.FindQemu(i)
	if err != nil {
		return nil, err
	}
	windowed := false
	if wasRunning {
		windowed = s.QemuWindowed(p)
	}

	if action == "status" {
		if !wasRunning {
			if res.RamdiskPatched || Record(s.Root.InstanceMeta(i)) {
				if Record(s.Root.InstanceMeta(i)) && s.checkKernelSUProof(in, ramdisk) == nil {
					res.State, res.Installed = "installed", true
				} else {
					res.State = "partial"
				}
			} else if HasGuestData(s.Root.InstanceMeta(i)) {
				res.State = "partial"
			} else {
				res.State = "absent"
			}
			return res, nil
		}
		if !Record(s.Root.InstanceMeta(i)) || s.checkKernelSUProof(in, ramdisk) != nil {
			if res.RamdiskPatched || HasGuestData(s.Root.InstanceMeta(i)) || Record(s.Root.InstanceMeta(i)) {
				res.State = "partial"
			} else {
				res.State = "absent"
			}
			return res, nil
		}
		ver, mods, serr := s.GuestStatus(ctx, i)
		if serr != nil {
			if res.RamdiskPatched || HasGuestData(s.Root.InstanceMeta(i)) {
				res.State = "partial"
			} else {
				res.State = "absent"
			}
			s.Log.Warnf("%s", serr)
			if errs.OutputOf(serr) != "" {
				s.Log.Infof("%s", errs.LogText(serr))
			}
			res.Warnings = append(res.Warnings, errs.As(serr).Message)
			return res, nil
		}
		res.State = "installed"
		res.Installed = true
		res.Version = ver
		res.Modules = mods
		return res, nil
	}

	boot := func(bootCtx context.Context, win bool, override string) error {
		// Trial boots use a private ramdisk through the whole boot. Defer a pending
		// bridge installation and its own restart to a stock or normal boot.
		warnings, err := s.Start(bootCtx, i, StartOptions{Window: win, BridgeLocked: true, NoBridge: override != "", KernelSURamdisk: override})
		if err == nil {
			res.Warnings = append(res.Warnings, warnings...)
		}
		return err
	}
	stop := func(stopCtx context.Context) error {
		w, err := s.Stop(stopCtx, i)
		res.Warnings = append(res.Warnings, w...)
		return err
	}

	if action == "install" {
		if err := s.kernelSUReady(in); err != nil {
			return res, err
		}
		staging, err := os.MkdirTemp(in.Dir, ".modavd-kernelsu-")
		if err != nil {
			return res, err
		}
		defer os.RemoveAll(staging)
		for folder, names := range map[string][]string{
			s.KernelSUImageDir(in): {"ramdisk.img", "kernel-ranchu"},
			s.KernelSUDir():        {"ksuinit", "kernelsu.ko", "ksud", "KernelSU.apk", "meta-overlayfs.zip", "source.properties"},
		} {
			for _, name := range names {
				if err := copyFileBytes(filepath.Join(folder, name), filepath.Join(staging, name)); err != nil {
					return res, fmt.Errorf("snapshot %s: %w", name, err)
				}
			}
		}
		if err := s.FilesReady(staging, filepath.Join(staging, "kernel-ranchu")); err != nil {
			return res, err
		}
		candidate := filepath.Join(staging, kernelSURamdiskName)
		if err := s.PatchRamdisk(
			filepath.Join(staging, "ramdisk.img"),
			filepath.Join(staging, "ksuinit"), filepath.Join(staging, "kernelsu.ko"), candidate,
		); err != nil {
			return res, errs.WrapCause(errs.Internal, err, "未能为实例 %d 准备 KernelSU 启动文件：%s", i)
		}
		proof, err := kernelSUProofFor(staging, staging, candidate)
		if err != nil {
			return res, err
		}
		if current, err := s.makeKernelSUProof(in, candidate); err != nil || current != proof {
			return res, errs.New(errs.NotReady, "KernelSU 启动文件或构建输入在安装过程中发生变化")
		}
		restore := func(startErr error, candidateRunning bool) (*KernelSUResult, error) {
			if s.InstallerXNeedsRecovery(startErr) {
				return res, startErr
			}
			cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), DefaultBootTimeout)
			defer cancel()
			if candidateRunning {
				if cleanupErr := stop(cleanCtx); cleanupErr != nil {
					return res, RecoveryError(startErr, cleanupErr)
				}
			}
			if wasRunning {
				if cleanupErr := boot(cleanCtx, windowed, ""); cleanupErr != nil {
					return res, RecoveryError(startErr, cleanupErr)
				}
			} else {
				res.Stopped = true
			}
			// the manager says "put back" only with this; a ramdisk rollback that failed before is not put back
			if errs.DetailsOf(startErr)["kernelsu_recovery_error"] == "" {
				startErr = errs.WithDetail(startErr, "kernelsu_restored", "true")
			}
			return res, startErr
		}
		if !OwnsData(s.Root.InstanceMeta(i)) {
			if !wasRunning {
				if err := boot(ctx, false, ""); err != nil {
					if errs.CodeOf(err) == errs.Busy {
						return res, err
					}
					return restore(err, true)
				}
			}
			if err := s.GuestDataCheck(ctx, i); err != nil {
				if wasRunning {
					return res, err
				}
				return restore(err, true)
			}
			if !wasRunning {
				if err := stop(ctx); err != nil {
					return restore(err, true)
				}
			}
		}
		if wasRunning {
			if err := stop(ctx); err != nil {
				return res, err
			}
			res.Restarted = true
		}
		if err := boot(ctx, false, candidate); err != nil {
			if errs.CodeOf(err) == errs.Busy {
				return res, err
			}
			return restore(err, true)
		}
		if err := s.setKernelSUCleanupState(i, true, false); err != nil {
			return restore(err, true)
		}
		if err := s.GuestInstall(ctx, i, staging); err != nil {
			return restore(err, true)
		}
		if err := stop(ctx); err != nil {
			return restore(err, true)
		}
		res.Restarted = true
		if err := boot(ctx, windowed, candidate); err != nil {
			if errs.CodeOf(err) == errs.Busy {
				return res, err
			}
			return restore(err, true)
		}
		ver, mods, err := s.GuestStatus(ctx, i)
		if err != nil {
			return restore(err, true)
		}
		if !wasRunning {
			if err := stop(ctx); err != nil {
				return restore(err, true)
			}
			res.Stopped = true
		}
		current, err := s.makeKernelSUProof(in, candidate)
		if err != nil || current != proof {
			if err == nil {
				err = errs.New(errs.NotReady, "KernelSU 启动文件或构建输入在安装过程中发生变化")
			}
			return restore(err, wasRunning)
		}
		if err := s.commitKernelSURamdisk(i, candidate, ramdisk, proof); err != nil {
			return restore(err, wasRunning)
		}
		res.RamdiskPatched = true
		res.State, res.Installed, res.Version, res.Modules = "installed", true, ver, mods
		return res, nil
	}

	meta := s.Root.InstanceMeta(i)
	owned := OwnsData(meta)
	if purge && !owned && !MetaPurgePending(meta) {
		return res, errs.New(errs.NotReady, "无法确认这台实例中的 KernelSU 数据属于本管理器，不能清理")
	}
	if !res.RamdiskPatched && !Record(s.Root.InstanceMeta(i)) && !purge {
		res.State = "absent"
		return res, nil
	}
	if wasRunning {
		if err := stop(ctx); err != nil {
			return res, err
		}
	}
	// Clear activation first so every subsequent boot uses the stock ramdisk.
	if err := s.setKernelSUWanted(i, false); err != nil {
		return res, err
	}
	for _, path := range []string{ramdisk, ramdisk + ".json"} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return res, errs.Wrap(errs.Internal, err, fmt.Sprintf("无法移除实例 %d 的 KernelSU 启动文件", i)).WithOutput(err.Error())
		}
	}
	res.RamdiskPatched = false
	res.State = "absent"
	if wasRunning || purge {
		if err := boot(ctx, windowed, ""); err != nil {
			return res, err
		}
		res.Restarted = wasRunning
	}
	if purge {
		retained, purgeErr := s.GuestPurge(ctx, i, !owned)
		if retained {
			res.State = "partial"
			res.Warnings = append(res.Warnings, "已保留 meta-overlayfs，因为可能还有其他模块数据，或无法确认文件归属。处理后可重试彻底移除。")
		}
		if purgeErr == nil {
			purgeErr = s.setKernelSUCleanupState(i, false, retained)
		}
		if !wasRunning {
			cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), DefaultBootTimeout)
			defer cancel()
			stopErr := stop(cleanCtx)
			res.Stopped = stopErr == nil
			if stopErr != nil {
				purgeErr = RecoveryError(purgeErr, stopErr)
			}
		}
		if purgeErr != nil {
			return res, purgeErr
		}
	}
	return res, nil
}

func RecoveryError(original, recovery error) error {
	if original == nil {
		return recovery
	}
	return errs.WithDetail(original, "kernelsu_recovery_error", recovery.Error())
}

// KernelSUModules lists installed KernelSU modules on a running instance.
func (s Service) KernelSUModules(ctx context.Context, i int) ([]KernelSUModule, error) {
	if _, err := s.kernelSUCheck(i, "modules"); err != nil {
		return nil, err
	}
	unlock, err := s.LockBridgeOperation(i)
	if err != nil {
		return nil, err
	}
	defer unlock()
	_, running, err := s.FindQemu(i)
	if err != nil {
		return nil, err
	}
	if !running {
		return nil, s.PlayStoreNotRunning(i)
	}
	_, mods, err := s.GuestStatus(ctx, i)
	if err != nil {
		return nil, err
	}
	return mods, nil
}

// KernelSUInstallModules validates, orders (metamodule -> Zygisk -> LSPosed/other), pushes, and
// installs one or more KernelSU module zip archives in one pass, then optionally cold restarts once.
func (s Service) KernelSUInstallModules(ctx context.Context, i int, zipPaths []string, restart bool) (*KernelSUModuleInstallResult, error) {
	if len(zipPaths) == 0 {
		return nil, errs.New(errs.Usage, "请至少给出一个 KernelSU 模块压缩包（.zip）")
	}
	metas := make([]kernelsu.ModuleArchiveMeta, 0, len(zipPaths))
	for _, zp := range zipPaths {
		fi, err := os.Stat(zp)
		if err != nil {
			return nil, errs.Newf(errs.NotFound, "找不到模块压缩包 %s", filepath.Base(zp)).WithOutput(zp)
		}
		if !fi.Mode().IsRegular() {
			return nil, errs.Newf(errs.InvalidArgument, "模块压缩包 %s 不是普通文件", filepath.Base(zp)).WithOutput(zp)
		}
		meta, err := kernelsu.InspectModuleZip(zp)
		if err != nil {
			return nil, errs.WrapCause(errs.InvalidArgument, err, "模块压缩包 %s 无效：%s", filepath.Base(zp))
		}
		metas = append(metas, meta)
	}
	sort.SliceStable(metas, func(a, b int) bool {
		return metas[a].InstallPriority() < metas[b].InstallPriority()
	})

	unlock, err := s.LockBridgeOperation(i)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := s.kernelSUCheck(i, "module-install"); err != nil {
		return nil, err
	}
	if err := s.OverlayPendingError(i); err != nil {
		return nil, err
	}

	res := &KernelSUModuleInstallResult{
		Index:     i,
		Installed: []kernelsu.ModuleArchiveMeta{},
		Modules:   []KernelSUModule{},
		Warnings:  []string{},
	}
	p, wasRunning, err := s.FindQemu(i)
	if err != nil {
		return nil, err
	}
	windowed := false
	if wasRunning {
		windowed = s.QemuWindowed(p)
	}
	ours := false
	boot := func(win bool) error {
		warnings, err := s.Start(ctx, i, StartOptions{Window: win, BridgeLocked: true})
		ours = errs.CodeOf(err) != errs.Busy
		if err != nil {
			return err
		}
		res.Warnings = append(res.Warnings, warnings...)
		return nil
	}
	stop := func() error {
		w, err := s.Stop(ctx, i)
		res.Warnings = append(res.Warnings, w...)
		return err
	}
	fail := func(err error) (*KernelSUModuleInstallResult, error) {
		if wasRunning || !ours || s.InstallerXNeedsRecovery(err) {
			return res, err
		}
		w, serr := s.Stop(context.WithoutCancel(ctx), i)
		res.Warnings = append(res.Warnings, w...)
		if serr == nil {
			res.Stopped = true
		}
		return res, err
	}

	if !wasRunning {
		if err := boot(false); err != nil {
			return fail(err)
		}
	}
	for _, meta := range metas {
		if err := s.GuestModInst(ctx, i, meta.Path); err != nil {
			return fail(kernelSUModuleInstallError(res.Installed, err))
		}
		res.Installed = append(res.Installed, meta)
	}
	if restart {
		if err := stop(); err != nil {
			return fail(kernelSUModuleInstallError(res.Installed, err))
		}
		res.Restarted = true
		if err := boot(windowed); err != nil {
			return fail(kernelSUModuleInstallError(res.Installed, err))
		}
	}
	if _, mods, err := s.GuestStatus(ctx, i); err == nil {
		res.Modules = mods
	}
	if !wasRunning {
		if err := stop(); err != nil {
			return res, kernelSUModuleInstallError(res.Installed, err)
		}
		res.Stopped = true
	}
	return res, nil
}

func kernelSUModuleInstallError(installed []kernelsu.ModuleArchiveMeta, err error) error {
	if len(installed) == 0 {
		return err
	}
	ids := make([]string, 0, len(installed))
	for _, mod := range installed {
		ids = append(ids, mod.ID)
	}
	encoded, _ := json.Marshal(ids)
	return errs.WithDetail(errs.Wrap(errs.CodeOf(err), err,
		fmt.Sprintf("批量导入未完成，已写入的模块可能在下次启动生效（%s）：%s", strings.Join(ids, "、"), errs.As(err).Message)),
		"kernelsu_written_modules", string(encoded))
}

// KernelSURemoveModule uninstalls one KernelSU module by its module ID.
func (s Service) KernelSURemoveModule(ctx context.Context, i int, id string, restart bool) (*KernelSUModuleRemoveResult, error) {
	id = strings.TrimSpace(id)
	if !kernelsu.ModuleID.MatchString(id) {
		return nil, errs.Newf(errs.InvalidArgument, "模块 ID「%s」不合法（须以字母开头，且至少两个字符）", id)
	}
	unlock, err := s.LockBridgeOperation(i)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := s.kernelSUCheck(i, "module-remove"); err != nil {
		return nil, err
	}
	if err := s.OverlayPendingError(i); err != nil {
		return nil, err
	}

	res := &KernelSUModuleRemoveResult{
		Index:    i,
		ID:       id,
		Modules:  []KernelSUModule{},
		Warnings: []string{},
	}
	p, wasRunning, err := s.FindQemu(i)
	if err != nil {
		return nil, err
	}
	windowed := false
	if wasRunning {
		windowed = s.QemuWindowed(p)
	}
	ours := false
	boot := func(win bool) error {
		warnings, err := s.Start(ctx, i, StartOptions{Window: win, BridgeLocked: true})
		ours = errs.CodeOf(err) != errs.Busy
		if err != nil {
			return err
		}
		res.Warnings = append(res.Warnings, warnings...)
		return nil
	}
	stop := func() error {
		w, err := s.Stop(ctx, i)
		res.Warnings = append(res.Warnings, w...)
		return err
	}
	fail := func(err error) (*KernelSUModuleRemoveResult, error) {
		if wasRunning || !ours || s.InstallerXNeedsRecovery(err) {
			return res, err
		}
		w, serr := s.Stop(context.WithoutCancel(ctx), i)
		res.Warnings = append(res.Warnings, w...)
		if serr == nil {
			res.Stopped = true
		}
		return res, err
	}

	if !wasRunning {
		if err := boot(false); err != nil {
			return fail(err)
		}
	}
	if err := s.GuestModRem(ctx, i, id); err != nil {
		return fail(err)
	}
	if restart {
		if err := stop(); err != nil {
			return fail(err)
		}
		res.Restarted = true
		if err := boot(windowed); err != nil {
			return fail(err)
		}
	}
	if _, mods, err := s.GuestStatus(ctx, i); err == nil {
		res.Modules = mods
	}
	if !wasRunning {
		if err := stop(); err != nil {
			return res, err
		}
		res.Stopped = true
	}
	return res, nil
}

// ---- Guest operations over private ADB -----------------------------------------------------------------------------

func (s Service) RunKernelSUGuestDataCheck(ctx context.Context, i int) error {
	// Check the stock guest: the KernelSU trial boot itself can create data.
	command := "su 0 sh -c 'if [ -e /data/adb/ksu ] || [ -L /data/adb/ksu ] || [ -e /data/adb/ksud ] || [ -L /data/adb/ksud ]; then echo existing; else pm list packages " + kernelSUAppPackage + "; fi'"
	res := s.Shell(ctx, i, command, kernelSUCmdTimeout)
	if res.Code != 0 {
		return errs.Newf(errs.NotReady, "无法确认实例 %d 中是否已有 KernelSU 数据", i).
			WithOutput(fmt.Sprintf("exit %d\n%s", res.Code, res.Out)).
			WithAdvice("请重新启动实例后再试")
	}
	for _, line := range strings.Split(res.Out, "\n") {
		if line = strings.TrimSpace(line); line == "existing" || line == "package:"+kernelSUAppPackage {
			return errs.Newf(errs.NotReady, "实例 %d 已有未受管理的 KernelSU 数据或应用", i)
		}
	}
	return nil
}

func (s Service) RunKernelSUGuestInstall(ctx context.Context, i int, ksuDir string) error {
	serial := s.Root.Ports().Serial(i)
	sh := func(cmd string, timeout time.Duration) adb.Result { return s.Shell(ctx, i, cmd, timeout) }
	if res := sh("su 0 rm -rf "+kernelSUGuestTmpDir+" && mkdir -p "+kernelSUGuestTmpDir, 0); res.Code != 0 {
		return errs.Newf(errs.LaunchFailed, "实例 %d 无法创建安装 KernelSU 所需的临时文件夹", i).
			WithOutput(fmt.Sprintf("%s: exit %d\n%s", kernelSUGuestTmpDir, res.Code, res.Out)).
			WithAdvice("请重新启动实例后再试")
	}
	defer sh("su 0 rm -rf "+kernelSUGuestTmpDir, 0)

	for _, name := range []string{"ksud", "KernelSU.apk", "meta-overlayfs.zip"} {
		local := filepath.Join(ksuDir, name)
		res := s.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: kernelSUPushTimeout, Reregister: true},
			"push", local, kernelSUGuestTmpDir+"/"+name)
		if res.Code != 0 {
			return errs.Newf(errs.LaunchFailed, "实例 %d 未能接收 KernelSU 安装文件", i).
				WithOutput(fmt.Sprintf("%s: exit %d\n%s", name, res.Code, res.Out)).
				WithAdvice("请重新启动实例后再试")
		}
	}

	// Install ksud and initialize /data/adb/ksu/bin/{ksud,resetprop,busybox}.
	initCmd := fmt.Sprintf("su 0 sh -c 'mkdir -p /data/adb && cp %s/ksud /data/adb/ksud && chmod 0755 /data/adb/ksud && /data/adb/ksud install'", kernelSUGuestTmpDir)
	if res := sh(initCmd, kernelSUCmdTimeout); res.Code != 0 {
		return errs.Newf(errs.LaunchFailed, "实例 %d 未能完成 KernelSU 的初始设置", i).
			WithOutput(fmt.Sprintf("exit %d\n%s", res.Code, res.Out)).
			WithAdvice("请重新启动实例后再试")
	}

	if _, err := s.runKernelSUKernelProbe(ctx, i); err != nil {
		return err
	}

	// Install KernelSU Manager APK.
	if res := sh(fmt.Sprintf("su 0 pm install -r %s/KernelSU.apk", kernelSUGuestTmpDir), kernelSUCmdTimeout); res.Code != 0 || !strings.Contains(res.Out, "Success") {
		return errs.Newf(errs.LaunchFailed, "实例 %d 未能安装 KernelSU Manager 应用", i).
			WithOutput(fmt.Sprintf("exit %d\n%s", res.Code, res.Out)).
			WithAdvice("请重新启动实例后再试")
	}

	// Install meta-overlayfs metamodule (takes effect after cold reboot).
	if res := sh(fmt.Sprintf("su 0 /data/adb/ksud module install %s/meta-overlayfs.zip", kernelSUGuestTmpDir), kernelSUCmdTimeout); res.Code != 0 {
		return errs.Newf(errs.LaunchFailed, "实例 %d 未能安装 KernelSU 所需的基础模块", i).
			WithOutput(fmt.Sprintf("meta-overlayfs: exit %d\n%s", res.Code, res.Out)).
			WithAdvice("请重新启动实例后再试")
	}

	_ = sh("su 0 sync", 0)
	return nil
}

func (s Service) RunKernelSUGuestStatus(ctx context.Context, i int) (string, []KernelSUModule, error) {
	sh := func(cmd string, timeout time.Duration) adb.Result { return s.Shell(ctx, i, cmd, timeout) }
	version, err := s.runKernelSUKernelProbe(ctx, i)
	if err != nil {
		return "", nil, err
	}

	lRes := sh("su 0 /data/adb/ksud module list", kernelSUCmdTimeout)
	if lRes.Code != 0 {
		return version, nil, errs.Newf(errs.LaunchFailed, "无法读取实例 %d 的 KernelSU 模块列表", i).
			WithOutput(fmt.Sprintf("exit %d\n%s", lRes.Code, lRes.Out)).
			WithAdvice("请重新启动实例后再试")
	}
	mods, err := ParseModuleList(lRes.Out)
	if err != nil {
		return version, nil, errs.Wrap(errs.LaunchFailed, err, fmt.Sprintf("实例 %d 的 KernelSU 模块列表格式无法识别", i)).WithAdvice("请重新启动实例后再试")
	}
	return version, mods, nil
}

func ProbeVersion(out string) (string, bool) {
	var version, uapi, lkm string
	for _, line := range strings.Split(out, "\n") {
		field, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch field {
		case "version":
			version = strings.TrimSpace(value)
		case "uapi_version":
			uapi = strings.TrimSpace(value)
		case "lkm":
			lkm = strings.TrimSpace(value)
		}
	}
	return version, version == kernelsu.KernelVersionCode && uapi == kernelsu.KernelUAPIVersion && lkm == "true"
}

func (s Service) runKernelSUKernelProbe(ctx context.Context, i int) (string, error) {
	res := s.Shell(ctx, i, "su 0 /data/adb/ksud debug info", kernelSUCmdTimeout)
	ver, ok := ProbeVersion(res.Out)
	if res.Code != 0 || !ok {
		return "", errs.Newf(errs.NotReady, "无法确认实例 %d 的系统是否支持 KernelSU", i).
			WithOutput(fmt.Sprintf("exit %d\n%s", res.Code, res.Out)).
			WithAdvice("请重新启动实例后再试")
	}
	return ver, nil
}

func (s Service) RunKernelSUGuestPurge(ctx context.Context, i int, metaOnly bool) (bool, error) {
	// The caller has checked the cleanup record and booted the stock ramdisk.
	script := kernelSUGuestPurgeScript
	if !metaOnly {
		script += "rm -rf \"$adb/ksu\" \"$adb/ksud\" || exit 1\n"
	}
	res := s.Su(ctx, i, script+"sync\n", kernelSUCmdTimeout)
	if res.Code != 0 {
		return false, errs.Newf(errs.LaunchFailed, "实例 %d 的 KernelSU 数据未能清理完毕", i).
			WithOutput(fmt.Sprintf("exit %d\n%s", res.Code, res.Out)).
			WithAdvice("请重新启动实例后再试")
	}
	retained := slices.Contains(strings.Fields(res.Out), "meta-overlayfs-retained")
	if metaOnly {
		return retained, nil
	}
	apk := s.Shell(ctx, i, "su 0 pm uninstall "+kernelSUAppPackage, kernelSUCmdTimeout)
	if apk.Code != 0 {
		left := s.Shell(ctx, i, "su 0 pm path "+kernelSUAppPackage, kernelSUCmdTimeout)
		if left.Code == 0 || strings.Contains(left.Out, "package:") {
			return retained, errs.Newf(errs.LaunchFailed, "实例 %d 未能卸载 KernelSU Manager 应用", i).
				WithOutput(fmt.Sprintf("exit %d\n%s", apk.Code, apk.Out)).
				WithAdvice("请重新启动实例后再试")
		}
	}
	return retained, nil
}

// Only remove files from the bundled meta-overlayfs 1.3.1 installation. Check
// both module directories and the ext4 image, which may hold other modules.
const GuestPurgeScript = kernelSUGuestPurgeScript

const kernelSUGuestPurgeScript = `
adb=/data/adb
active=$adb/modules/meta-overlayfs
pending=$adb/modules_update/meta-overlayfs
link=$adb/metamodule

exists() { [ -e "$1" ] || [ -L "$1" ]; }

regular_file() { [ -f "$1" ] && [ ! -L "$1" ]; }

same_file() {
    regular_file "$1" || return 1
    sum=$(sha256sum "$1") || return 1
    [ "${sum%% *}" = "$2" ]
}

empty_dir() {
    [ -d "$1" ] && [ ! -L "$1" ] &&
        children=$(find "$1" -mindepth 1 -maxdepth 1 -print) && [ -z "$children" ]
}

ext4_number() {
    printf "%s\n" "$superblock" | sed -n "s/^$1:[[:space:]]*\([0-9][0-9]*\)[[:space:]]*$/\1/p"
}

ext4_hex() {
    bytes=$(od -An -v -tx1 -j "$2" -N "$3" "$1") || return 1
    printf "%s" "$bytes" | tr -d "[:space:]"
}

# Accept only directory inodes with the expected size and one inline extent.
ext4_dir_block() (
    blocks=$3
    words=$(od -An -v -tu4 -j "$2" -N 112 "$1") || exit 1
    set -- $words
    [ "$#" -eq 28 ] || exit 1
    # Little-endian inode words through i_size_high. The i_block extent
    # header has magic 0xf30a, one entry, capacity four and depth zero.
    [ "$(($1 & 61440))" -eq 16384 ] && [ "$2" -eq "$((blocks * 4096))" ] &&
        [ "$9" -eq 524288 ] && [ "${28}" -eq 0 ] &&
        [ "${11}" -eq 127754 ] && [ "${12}" -eq 4 ] &&
        [ "${14}" -eq 0 ] && [ "${15}" -eq "$blocks" ] &&
        [ "${16}" -gt 0 ] && [ "$((${16} + blocks))" -le 524288 ] || exit 1
    printf "%s\n" "${16}"
)

# The stock kernel cannot use the original KernelSU label for loop I/O.
# Read only the known 2 GiB layout created by Android 14 meta-overlayfs.
empty_bundled_ext4() (
    image=$1
    [ "$(ext4_number "Free inodes")" = 131061 ] || exit 1
    # Inode table pointer in group descriptor zero (block 1, byte 8).
    table=$(od -An -v -tu4 -j 4104 -N 4 "$image") || exit 1
    set -- $table
    [ "$#" -eq 1 ] && [ "$1" -gt 0 ] && [ "$1" -lt 32768 ] || exit 1
    table=$(($1 * 4096))
    # Inodes 2 (root) and 11 (lost+found), with 256 bytes per inode.
    root_block=$(ext4_dir_block "$image" "$((table + 256))" 1) || exit 1
    found_block=$(ext4_dir_block "$image" "$((table + 2560))" 4) || exit 1

    # The root block contains only ".", "..", and inode 11 named "lost+found".
    # The final record spans the rest of the block.
    dot=020000000c0001022e000000
    dotdot=020000000c0002022e2e0000
    found=0b000000e80f0a026c6f73742b666f756e64
    [ "$(ext4_hex "$image" "$((root_block * 4096))" 42)" = "$dot$dotdot$found" ] || exit 1

    # In lost+found, ".." spans the rest of the first block. Each other
    # block is a single free record (inode zero, record length 4096).
    found_dots=0b0000000c0001022e00000002000000f40f02022e2e
    [ "$(ext4_hex "$image" "$((found_block * 4096))" 22)" = "$found_dots" ] || exit 1
    for offset in 1 2 3; do
        [ "$(ext4_hex "$image" "$(((found_block + offset) * 4096))" 8)" = 0000000000100000 ] || exit 1
    done
)

empty_image() (
    regular_file "$1" || exit 1
    identity=$(stat -c "%d:%i:%s:%y:%z" "$1") || exit 1
    # A read-only mount can expose an incomplete directory tree if recovery is pending.
    superblock=$(LC_ALL=C tune2fs -l "$1") || exit 1
    printf "%s\n" "$superblock" | grep -Eq "^Filesystem state:[[:space:]]+clean$" || exit 1
    features=$(printf "%s\n" "$superblock" | grep "^Filesystem features:") || exit 1
    case " $features " in
        *" needs_recovery "*) exit 1 ;;
    esac
    LC_ALL=C e2fsck -f -n "$1" >/dev/null 2>&1 || exit 1
    bundled_features="ext_attr dir_index filetype extent sparse_super large_file huge_file uninit_bg dir_nlink extra_isize"
    if printf "%s\n" "$features" | grep -Eq "^Filesystem features:[[:space:]]+$bundled_features[[:space:]]*$" &&
        [ "$(ext4_number "First block")" = 0 ] && [ "$(ext4_number "Block size")" = 4096 ] &&
        [ "$(ext4_number "Blocks per group")" = 32768 ] && [ "$(ext4_number "Inode size")" = 256 ] &&
        [ "$(ext4_number "First inode")" = 11 ] && [ "$(ext4_number "Inode count")" = 131072 ] &&
        [ "$(ext4_number "Block count")" = 524288 ] && [ "$(stat -c "%s" "$1")" = 2147483648 ]; then
        attached=$(losetup -j "$1") && [ -z "$attached" ] || exit 1
        verified_empty=
        empty_bundled_ext4 "$1" && verified_empty=1
        regular_file "$1" && [ "$(stat -c "%d:%i:%s:%y:%z" "$1")" = "$identity" ] || exit 1
        if [ -n "$verified_empty" ]; then
            exit 0
        fi
        # The byte check recognizes one layout. Try the regular read-only mount
        # when the image stayed unchanged but its layout did not match.
    fi
    probe=$(mktemp -d "$adb/.modavd-meta.XXXXXX") || exit 1
    loop=
    mounted=
    cleanup_image() {
        if [ -n "$mounted" ]; then
            # Keep the loop attachment so both mount outcomes use the same teardown.
            umount -D "$probe" || return 1
            mounted=
        fi
        if [ -n "$loop" ]; then
            losetup -d "$loop" || return 1
            loop=
        fi
    }
    trap "cleanup_image; rmdir \"\$probe\"" EXIT
    trap "exit 1" HUP INT TERM
    # Toybox mount can leave its implicit loop device attached if mounting fails.
    # Own the attachment explicitly so the backing file cannot pin /data at shutdown.
    loop=$(losetup -f -r -s "$1") && [ -n "$loop" ] || exit 1
    # noload prevents journal replay, even for a read-only ext4 mount.
    mount -t ext4 -o ro,noload,nodev,nosuid,noexec "$loop" "$probe" || exit 1
    mounted=1
    # mke2fs leaves an empty lost+found directory in a new image.
    unexpected=$(find "$probe" -mindepth 1 -maxdepth 1 ! -name lost+found -print) || exit 1
    [ -z "$unexpected" ] || exit 1
    if exists "$probe/lost+found"; then
        empty_dir "$probe/lost+found" || exit 1
    fi
    cleanup_image
)

bundled_meta() {
    [ -d "$1" ] && [ ! -L "$1" ] && ls -A "$1" >/dev/null || return 1
    same_file "$1/module.prop" 9c24bd27e1efd6d8568ab795b1787141185f9951794317d8338fbe8f38ee46d3 || return 1
    for path in "$1"/* "$1"/.[!.]* "$1"/..?*; do
        exists "$path" || continue
        case "${path##*/}" in
            module.prop) continue ;;
            meta-overlayfs) digest=4ff9a64aaff1095ee172bd16189b8ffb37cacf522523edebadd191547ef125b6 ;;
            metainstall.sh) digest=faadbf01b84638d3d11f806d4ede5fac421192d8f4d31d8c17e279cc62aa2dc3 ;;
            metamount.sh) digest=67ce384984fb43a8e17aad77c497891f9b2b17b2ba8601677b23be759be48a1d ;;
            metauninstall.sh) digest=833e1299a4ff3ae2f2c629e0f8cebf9f54026c2efe8d9614e51a4fe64c472e3a ;;
            post-mount.sh) digest=d27f99f18f674f8f3d6ccaf3806321ac18264318d5b20e53397fb9103dce2773 ;;
            uninstall.sh) digest=f8d62ca9523bb73216fa7d812f3bc07f4444f39f33bcb3c2b1bf00d65ef980ad ;;
            customize.sh) digest=9524097461a391997df79b699c14afbcac4be6ce73bcfe6f27e6532d4cc1f147 ;;
            update|disable|remove) regular_file "$path" && [ ! -s "$path" ] || return 1; continue ;;
            mnt) empty_dir "$path" || return 1; continue ;;
            modules.img) empty_image "$path" || return 1; continue ;;
            *) return 1 ;;
        esac
        same_file "$path" "$digest" || return 1
    done
}

remove_bundled_meta() {
    if exists "$1/mnt"; then
        rmdir "$1/mnt" || return 1
    fi
    # Only names approved by bundled_meta may be removed, even if the directory changes.
    rm -f "$1/meta-overlayfs" "$1/metainstall.sh" "$1/metamount.sh" "$1/metauninstall.sh" \
        "$1/post-mount.sh" "$1/uninstall.sh" "$1/customize.sh" "$1/update" "$1/disable" "$1/remove" \
        "$1/modules.img" "$1/module.prop" && rmdir "$1"
}

clean_meta() {
    for parent in "$adb/modules" "$adb/modules_update"; do
        if exists "$parent"; then
            [ -d "$parent" ] && [ ! -L "$parent" ] && ls -A "$parent" >/dev/null || return 2
        fi
    done

    target=
    if [ -L "$link" ]; then
        target=$(readlink "$link") || return 2
    fi
    if ! exists "$active" && ! exists "$pending" && [ "$target" != "$active" ]; then
        return 0
    fi

    for parent in "$adb/modules" "$adb/modules_update"; do
        for entry in "$parent"/* "$parent"/.[!.]* "$parent"/..?*; do
            if exists "$entry" && [ "$entry" != "$parent/meta-overlayfs" ]; then
                return 2
            fi
        done
    done

    # Refuse unexpected mounts on the parents and below either module directory.
    if grep -Eq " /data/adb(/(modules|modules_update)(/meta-overlayfs(/[^ ]*)?)?)? " /proc/self/mountinfo; then
        return 2
    elif [ "$?" -ne 1 ]; then
        return 1
    fi
    for dir in "$active" "$pending"; do
        if exists "$dir"; then
            bundled_meta "$dir" || return 2
        fi
    done
    for dir in "$active" "$pending"; do
        if exists "$dir"; then
            remove_bundled_meta "$dir" || return 1
        fi
    done
    if [ "$target" = "$active" ]; then
        rm "$link" || return 1
    fi
}

if [ -L "$adb" ] || { exists "$adb" && [ ! -d "$adb" ]; }; then
    exit 1
fi
clean_meta
case $? in
    0)
        for parent in "$adb/modules" "$adb/modules_update"; do
            if [ -d "$parent" ] && [ ! -L "$parent" ]; then
                # A shared parent is only removed while empty.
                rmdir "$parent" 2>/dev/null || :
            fi
        done
        ;;
    2) echo meta-overlayfs-retained ;;
    *) exit 1 ;;
esac
`

func (s Service) RunKernelSUGuestModuleInstall(ctx context.Context, i int, localZip string) error {
	serial := s.Root.Ports().Serial(i)
	sh := func(cmd string, timeout time.Duration) adb.Result { return s.Shell(ctx, i, cmd, timeout) }
	if res := sh("su 0 mkdir -p "+kernelSUGuestTmpDir, 0); res.Code != 0 {
		return errs.Newf(errs.LaunchFailed, "实例 %d 无法创建安装模块所需的临时文件夹", i).
			WithOutput(fmt.Sprintf("%s: exit %d\n%s", kernelSUGuestTmpDir, res.Code, res.Out)).
			WithAdvice("请重新启动实例后再试")
	}
	remote := kernelSUGuestTmpDir + "/module.zip"
	defer sh("su 0 rm -f "+remote, 0)

	if res := s.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: kernelSUPushTimeout, Reregister: true},
		"push", localZip, remote); res.Code != 0 {
		return errs.Newf(errs.LaunchFailed, "实例 %d 未能接收模块安装包 %s", i, filepath.Base(localZip)).
			WithOutput(fmt.Sprintf("exit %d\n%s", res.Code, res.Out)).
			WithAdvice("请重新启动实例后再试")
	}
	if res := sh("su 0 /data/adb/ksud module install "+remote, kernelSUCmdTimeout); res.Code != 0 {
		return errs.Newf(errs.LaunchFailed, "实例 %d 未能安装模块 %s", i, filepath.Base(localZip)).
			WithOutput(fmt.Sprintf("exit %d\n%s", res.Code, res.Out)).
			WithAdvice("请确认模块支持当前安卓版本后再试")
	}
	_ = sh("su 0 sync", 0)
	return nil
}

func (s Service) RunKernelSUGuestModuleRemove(ctx context.Context, i int, id string) error {
	sh := func(cmd string, timeout time.Duration) adb.Result { return s.Shell(ctx, i, cmd, timeout) }
	if res := sh("su 0 /data/adb/ksud module uninstall "+id, kernelSUCmdTimeout); res.Code != 0 {
		return errs.Newf(errs.LaunchFailed, "实例 %d 未能卸载模块 %s", i, id).
			WithOutput(fmt.Sprintf("exit %d\n%s", res.Code, res.Out)).
			WithAdvice("请重新启动实例后再试")
	}
	_ = sh("su 0 sync", 0)
	return nil
}

func ParseModuleList(raw string) ([]KernelSUModule, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return []KernelSUModule{}, nil
	}
	// ksud may print warnings before the JSON array; find the JSON array slice.
	start := strings.IndexByte(s, '[')
	end := strings.LastIndexByte(s, ']')
	if start < 0 || end < start {
		return nil, errs.New(errs.Internal, "KernelSU 未返回可识别的模块列表").
			WithOutput(raw)
	}
	var items []rawKSUModule
	if err := json.Unmarshal([]byte(s[start:end+1]), &items); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "KernelSU 未返回可识别的模块列表").WithOutput(raw)
	}
	out := make([]KernelSUModule, 0, len(items))
	for _, it := range items {
		out = append(out, KernelSUModule{
			ID:          it.ID,
			Name:        it.Name,
			Version:     it.Version,
			VersionCode: it.VersionCode,
			Author:      it.Author,
			Description: it.Description,
			Enabled:     bool(it.Enabled),
			Update:      bool(it.Update),
			Remove:      bool(it.Remove),
			Metamodule:  bool(it.Metamodule),
		})
	}
	slices.SortFunc(out, func(a, b KernelSUModule) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}
