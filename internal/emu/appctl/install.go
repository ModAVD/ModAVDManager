// Package apkinstall validates single-APK paths and installs them onto booted emulator
// instances while coordinating with the guest Vulkan fix lock.
package appctl

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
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
		return nil, errs.Newf(errs.Unsupported, "ModAVD 实例 %d 没有开机，请先开机再安装 APK", i)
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
		s.log().Warnf("ModAVD 实例 %d 安装 %s 失败: %s", i, name, res.Out)
		why := last
		if why == "" {
			why = "adb 返回 " + strconv.Itoa(res.Code)
		}
		return nil, errs.Newf(errs.Internal, "安装 %s 失败：%s", name, why)
	}
	s.log().Infof("ModAVD 实例 %d 已安装 %s", i, name)

	out := &InstallResult{Index: i, APK: path, Output: last}
	if man, err := apk.ReadManifest(path); err == nil && man != nil {
		out.Package = man.Package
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
			return nil, errs.Wrap(errs.Internal, err, "实例锁文件打不开: "+path)
		}
		if ok {
			return l, nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, errs.WithDetails(errs.Newf(errs.Busy, "实例 %d 正在挂驱动补丁，稍后再装", i).
				WithAdvice("挂补丁会重启安卓框架，装到一半会失败；等它挂完（start 返回）再装"), map[string]string{errs.Reason: "locked", errs.Lock: "guest"})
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
		return "", errs.Wrap(errs.InvalidArgument, err, "请给出安装包的完整路径（"+text+"）")
	}
	if !strings.EqualFold(filepath.Ext(abs), ".apk") {
		return "", errs.Newf(errs.InvalidArgument, "%s 不是 .apk 安装包（.xapk、拆分安装包暂不支持）", filepath.Base(abs))
	}
	if st, err := os.Stat(abs); err != nil || st.IsDir() {
		return "", errs.Newf(errs.InvalidArgument, "找不到安装包 %s", abs)
	}
	return abs, nil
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
