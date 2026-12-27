// Package apkinstall validates single-APK paths and installs them onto booted emulator
// instances while coordinating with the guest Vulkan fix lock.
package appctl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/apk"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	// apkInstallTimeout bounds `adb install -r` for 1-3 GB game APKs.
	apkInstallTimeout = 900 * time.Second
	statusAdbTimeout  = contract.StatusAdbTimeout
)

// InstallResult is returned by `modavd install`.
type InstallResult struct {
	Index   int    `json:"index"`
	APK     string `json:"apk"`
	Package string `json:"package"`
	Output  string `json:"output"`
}

// InstallService installs APKs on booted instances using callbacks into the core manager.
type InstallService struct {
	Root          *root.Root
	Log           *logx.Logger
	ADB           *adb.Client
	CheckInstance func(i int) error
	GuestLockPath func(i int) string
	QemuRunning   func(i int) (bool, error)
	BootCompleted func(ctx context.Context, i int, timeout time.Duration, reregister bool) bool
	GuestLockWait time.Duration
	GuestLockPoll time.Duration
}

func (s *InstallService) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

// Install installs a single .apk file onto a booted instance under the guest lock.
func (s *InstallService) Install(ctx context.Context, i int, apkPath string) (*InstallResult, error) {
	return s.install(ctx, i, apkPath, false)
}

func (s *InstallService) install(ctx context.Context, i int, apkPath string, preinstallMT bool) (*InstallResult, error) {
	path, err := checkAPKPath(apkPath)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	if err := s.CheckInstance(i); err != nil {
		return nil, err
	}
	guestLock, err := s.LockGuest(ctx, i)
	if err != nil {
		return nil, err
	}
	defer guestLock.Unlock()
	running, err := s.QemuRunning(i)
	if err != nil {
		return nil, err
	}
	if !running || !s.BootCompleted(ctx, i, statusAdbTimeout, true) {
		if err := contract.CtxErr(ctx); err != nil {
			return nil, err
		}
		return nil, errs.Newf(errs.Unsupported, "实例 %d 尚未开机完成，不能安装应用", i)
	}

	// The selected file may have moved or changed while the queued creation
	// booted or waited for the guest lock. Revalidate immediately before adb.
	if preinstallMT {
		if _, err := ValidateMTManagerAPK(path); err != nil {
			return nil, err
		}
	}
	s.log().Infof("ModAVD 实例 %d 安装 APK: %s", i, path)
	res := s.ADB.Run(ctx, adb.RunOptions{Serial: s.Root.Ports().Serial(i), Timeout: apkInstallTimeout, Reregister: true},
		"install", "-r", path)
	guestLock.Unlock()
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	last := resultLine(res.Out)
	if res.Code != 0 || !strings.HasPrefix(last, "Success") {
		err := InstallRefused(i, name, res.Out).WithOutput(fmt.Sprintf("exit %d: %s", res.Code, res.Out))
		s.log().Warnf("%s", err)
		s.log().Infof("%s", errs.LogText(err))
		return nil, err
	}
	s.log().Infof("ModAVD 实例 %d 已安装 %s", i, name)

	out := &InstallResult{Index: i, APK: path, Output: last}
	if man, err := apk.ReadManifest(path); err == nil && man != nil {
		out.Package = man.Package
	}
	return out, nil
}

// MTManagerPackage is verified from the selected APK, never inferred from its file name.
const MTManagerPackage = "bin.mt.plus"

// ValidateMTManagerAPK reads only the manifest of the user-selected local APK.
func ValidateMTManagerAPK(apkPath string) (string, error) {
	path, err := checkAPKPath(apkPath)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", errs.New(errs.InvalidArgument, "请选择非空的 MT 管理器 APK 文件")
	}
	manifest, err := apk.ReadManifest(path)
	if err != nil {
		return "", err
	}
	if manifest.Package != MTManagerPackage {
		return "", errs.New(errs.InvalidArgument, "所选 APK 不是 MT 管理器（包名必须为 bin.mt.plus）")
	}
	return path, nil
}

// InstallMT is the optional create step. It revalidates the chosen file at each
// instance (a queued batch may have waited), then uses the ordinary install
// service, including its guest lock, owned instance readiness and private adb.
func (s *InstallService) InstallMT(ctx context.Context, i int, apkPath string) error {
	if err := contract.CtxErr(ctx); err != nil {
		return err
	}
	installed, err := s.install(ctx, i, apkPath, true)
	if err != nil {
		return err
	}
	if installed.Package != "" && installed.Package != MTManagerPackage {
		return errs.New(errs.NotReady, "安装结果不是 MT 管理器")
	}
	result := s.ADB.Run(ctx, adb.RunOptions{Serial: s.Root.Ports().Serial(i), Timeout: 20 * time.Second, Reregister: true}, "shell", "pm path "+MTManagerPackage)
	if err := contract.CtxErr(ctx); err != nil {
		return err
	}
	present, known := parsePmPath(result)
	if result.Code != 0 || !known || !present {
		return errs.Newf(errs.NotReady, "实例 %d 未能确认 MT 管理器已安装", i).WithOutput(result.Out)
	}
	return nil
}

// LockGuest acquires the instance's guest lock, waiting up to GuestLockWait if held.
func (s *InstallService) LockGuest(ctx context.Context, i int) (*host.FileLock, error) {
	wait := s.GuestLockWait
	if wait <= 0 {
		wait = 30 * time.Second
	}
	poll := s.GuestLockPoll
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	path := s.GuestLockPath(i)
	deadline := time.Now().Add(wait)
	logged := false
	for {
		l, ok, err := host.TryLock(path)
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "无法开始安装应用").WithOutput(path + ": " + err.Error())
		}
		if ok {
			return l, nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, errs.WithDetails(errs.Newf(errs.Busy, "实例 %d 正在更新系统组件，暂不能安装应用", i).
				WithAdvice("请等实例开机完成后再安装"), map[string]string{errs.Reason: "locked", errs.Lock: "guest"})
		}
		if !logged {
			s.log().Infof("实例 %d 正在挂驱动补丁（会重启安卓框架），等它挂完再装（最多 %.0f 秒）", i, wait.Seconds())
			logged = true
		}
		select {
		case <-ctx.Done():
			return nil, contract.CtxErr(ctx)
		case <-time.After(min(poll, left)):
		}
	}
}

// checkAPKPath validates a single .apk path and returns its absolute path.
func checkAPKPath(apkPath string) (string, error) {
	text := strings.Trim(strings.TrimSpace(apkPath), `"`)
	if text == "" {
		return "", errs.New(errs.InvalidArgument, "请选择要安装的 APK 文件")
	}
	abs, err := filepath.Abs(text)
	if err != nil {
		return "", errs.Wrap(errs.InvalidArgument, err, "无法确定安装包的位置").WithOutput(text + ": " + err.Error()).WithAdvice("请重新选择要安装的文件")
	}
	if !strings.EqualFold(filepath.Ext(abs), ".apk") {
		return "", errs.Newf(errs.InvalidArgument, "%s 不是 .apk 安装包（.xapk、拆分安装包暂不支持）", filepath.Base(abs))
	}
	if st, err := os.Stat(abs); err != nil || st.IsDir() {
		return "", errs.Newf(errs.InvalidArgument, "找不到安装包 %s", filepath.Base(abs)).WithOutput(abs)
	}
	return abs, nil
}

// InstallRefused reports recognized package installer refusals. A negative index
// denotes the destination of a game import; otherwise name is the APK name.
func InstallRefused(index int, name, out string) *errs.Error {
	has := func(reasons ...string) bool {
		return slices.ContainsFunc(reasons, func(r string) bool { return strings.Contains(out, "INSTALL_FAILED_"+r) })
	}
	switch {
	case has("INSUFFICIENT_STORAGE"):
		if index >= 0 {
			return errs.Newf(errs.Internal, "实例 %d 的存储容量不足，未能安装 %s", index, name).WithAdvice("请在实例里删除不用的应用，或调高它的存储容量上限后再安装")
		}
		return errs.Newf(errs.Internal, "目标实例的存储容量不足，未能安装游戏 %s", name).WithAdvice("请在目标实例里删除不用的应用，或调高它的存储容量上限后再导入")
	case has("UPDATE_INCOMPATIBLE", "SHARED_USER_INCOMPATIBLE"):
		if index >= 0 {
			return errs.Newf(errs.Internal, "实例 %d 里已有来源不同的应用，不能覆盖安装 %s", index, name).WithAdvice("请使用与已安装应用来源相同的安装包")
		}
		return errs.Newf(errs.Internal, "目标实例里已有来源不同的游戏 %s，不能覆盖安装", name).WithAdvice("请换一个没有安装这个游戏的实例再导入")
	case has("VERSION_DOWNGRADE"):
		if index >= 0 {
			return errs.Newf(errs.Internal, "实例 %d 内已安装的应用版本更高，不能换成旧版本 %s", index, name).WithAdvice("请使用更新的安装包")
		}
		return errs.Newf(errs.Internal, "目标实例里的游戏 %s 版本更高，不能换成旧版本", name).WithAdvice("请先把来源里的游戏更新到最新版本再导入")
	case has("OLDER_SDK", "NEWER_SDK", "DEPRECATED_SDK_VERSION", "NO_MATCHING_ABIS", "CPU_ABI_INCOMPATIBLE"):
		if index >= 0 {
			return errs.Newf(errs.Internal, "应用 %s 与实例 %d 的安卓系统不兼容", name, index)
		}
		return errs.Newf(errs.Internal, "游戏 %s 不支持目标实例的安卓版本", name)
	case has("INVALID_APK") || strings.Contains(out, "INSTALL_PARSE_FAILED"):
		if index >= 0 {
			return errs.Newf(errs.Internal, "实例 %d 未能安装 %s，安装包无效", index, name).WithAdvice("请重新下载完整的安装包")
		}
		return errs.Newf(errs.Internal, "游戏 %s 的安装包无效，不能导入", name).WithAdvice("请在来源设备上重新安装完整的游戏")
	}
	if index >= 0 {
		return errs.Newf(errs.Internal, "实例 %d 未能安装 %s，没能识别原因", index, name)
	}
	return errs.Newf(errs.Internal, "目标实例未能安装游戏 %s，没能识别原因", name)
}

// resultLine returns the last non-empty trimmed line of adb install output.
func resultLine(s string) string {
	lines := strings.Split(s, "\n")
	for k := len(lines) - 1; k >= 0; k-- {
		if t := strings.TrimSpace(lines[k]); t != "" {
			return t
		}
	}
	return ""
}
