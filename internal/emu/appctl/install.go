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
	RunADB        func(context.Context, adb.RunOptions, ...string) adb.Result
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
	return s.install(ctx, i, apkPath, "")
}

// ValidateInstallPackage accepts an exact package name, never a launch activity.
func ValidateInstallPackage(pkg string) error {
	if !ValidPackage(pkg) {
		return errs.Newf(errs.InvalidArgument, "应用包名不对：「%s」", pkg)
	}
	return nil
}

// InstallNew requires an exact Android package name. An empty or invalid
// requirement must never select the ordinary replacement install.
func (s *InstallService) InstallNew(ctx context.Context, i int, apkPath, pkg string) (*InstallResult, error) {
	if err := ValidateInstallPackage(pkg); err != nil {
		return nil, err
	}
	return s.install(ctx, i, apkPath, pkg)
}

func packageMismatch(pkg string) *errs.Error {
	return errs.WithDetails(errs.Newf(errs.InvalidArgument, "安装包的包名与指定的 %s 不符，未安装", pkg),
		map[string]string{errs.Reason: "package_mismatch"})
}

// PackageInstallerSession reports an explicit --pkg rejection as INVALID_APK.
// Signature, version and split conflicts share that code, so check the
// package-specific detail on the same line before classifying a refusal.
func rejectedPackage(out, pkg string) bool {
	for line := range strings.Lines(out) {
		_, detail, invalid := strings.Cut(line, "INSTALL_FAILED_INVALID_APK:")
		if invalid && strings.Contains(detail, " specified package "+pkg+" inconsistent with ") {
			return true
		}
	}
	return false
}

func installArgs(path, pkg string) ([]string, error) {
	if pkg == "" {
		return []string{"install", "-r", path}, nil
	}
	manifest, err := apk.ReadManifest(path)
	if err != nil {
		return nil, err
	}
	if manifest.Package != pkg {
		return nil, packageMismatch(pkg)
	}
	// A host check alone cannot prevent a concurrent install or a changed
	// file. Ask Android to enforce both constraints in the install session.
	return []string{"install", "--no-incremental", "-R", "--pkg", pkg, path}, nil
}

func (s *InstallService) install(ctx context.Context, i int, apkPath, pkg string) (*InstallResult, error) {
	path, err := checkAPKPath(apkPath, pkg != "")
	if err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	if err := s.CheckInstance(i); err != nil {
		return nil, err
	}
	args, err := installArgs(path, pkg)
	if err != nil {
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

	s.log().Infof("ModAVD 实例 %d 安装 APK: %s", i, path)
	res := s.RunADB(ctx, adb.RunOptions{Serial: s.Root.Ports().Serial(i), Timeout: apkInstallTimeout, Reregister: true}, args...)
	guestLock.Unlock()
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	last := resultLine(res.Out)
	if res.Code != 0 || !strings.HasPrefix(last, "Success") {
		var err *errs.Error
		switch {
		case pkg != "" && rejectedPackage(res.Out, pkg):
			err = packageMismatch(pkg)
		case pkg != "" && strings.Contains(res.Out, "INSTALL_FAILED_ALREADY_EXISTS"):
			err = errs.WithDetails(errs.Newf(errs.InvalidArgument, "实例 %d 已安装 %s，未覆盖", i, pkg),
				map[string]string{errs.Reason: "package_already_installed"})
		default:
			err = InstallRefused(i, name, res.Out)
		}
		err.WithOutput(fmt.Sprintf("exit %d: %s", res.Code, res.Out))
		s.log().Warnf("%s", err)
		s.log().Infof("%s", errs.LogText(err))
		return nil, err
	}
	s.log().Infof("ModAVD 实例 %d 已安装 %s", i, name)

	out := &InstallResult{Index: i, APK: path, Output: last, Package: pkg}
	if pkg == "" {
		if man, err := apk.ReadManifest(path); err == nil && man != nil {
			out.Package = man.Package
		}
	}
	return out, nil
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
func checkAPKPath(apkPath string, firstInstall bool) (string, error) {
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
	// Replacement installs retain their previous symlink semantics.
	lookup := os.Stat
	if firstInstall {
		lookup = os.Lstat
	}
	st, err := lookup(abs)
	if err != nil {
		return "", errs.Newf(errs.InvalidArgument, "找不到安装包 %s", filepath.Base(abs)).WithOutput(err.Error())
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", errs.Newf(errs.InvalidArgument, "首次安装不支持符号链接，请直接选择 %s 指向的 APK 文件", filepath.Base(abs)).WithOutput(abs)
	}
	if !st.Mode().IsRegular() {
		return "", errs.Newf(errs.InvalidArgument, "安装包 %s 不是普通文件", filepath.Base(abs)).WithOutput(abs)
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
