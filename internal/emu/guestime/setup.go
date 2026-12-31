package guestime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"modavd/internal/emu/contract"
	"os"
	"strings"

	"modavd/internal/apk"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const HostChannelLine = "modavd_ime: host input method pipe service registered"

var HostMinBuild = root.EmuBuild{Minor: 35}

// FileSHA256 is the lower-case hex SHA-256 of a file, "" when it cannot be read.
func FileSHA256(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Service binds the host IME step to a Manager's root, log, selected-guest I/O and progress hooks.
type Service struct {
	Root         *root.Root
	Log          *logx.Logger
	GuestAt      func(context.Context, int) IO
	EmitProgress func(i int)
	OnInstall    func()
}

func fileContains(path, needle string) bool {
	if path == "" {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(b), needle)
}

// HostChannel verifies the modavd_ime channel. Windows accepts the 0.35.0+
// build contract or the current boot's registration log. Other hosts require
// that registration in the verified current emulator boot's log. why says what
// is missing.
func (s Service) HostChannel(launched bool, logPath string) (ok bool, why string) {
	build, known := s.Root.EmulatorBuild()
	// The build-number contract describes the Windows core. Other hosts need
	// the registration message from the boot being configured.
	if root.CurrentPlatform().Windows() && build.AtLeast(HostMinBuild) {
		return true, ""
	}
	if launched && fileContains(logPath, HostChannelLine) {
		return true, ""
	}
	if !root.CurrentPlatform().Windows() {
		return false, "当前开机日志没有 modavd_ime 通道注册记录"
	}
	if known {
		return false, fmt.Sprintf("模拟器版本 %s 低于 %s", build.VersionText(), HostMinBuild.VersionText())
	}
	return false, fmt.Sprintf("读不到模拟器版本（要 %s 起），模拟器日志里也没有 modavd_ime 通道", HostMinBuild.VersionText())
}

// SetupHost installs the host IME when missing, upgrades it when older, installs it again when the version is the
// same but the bytes differ, enables it and makes it the default by the rules (planHostIme), every boot (user 10-28:
// typing in the window should just work). Skipped quietly when the package has no APK or the emulator has no
// modavd_ime channel. Returns whether the default is the host IME at the end of the step (AUTO-MAS _setup_host_ime).
func (s Service) SetupHost(ctx context.Context, i int, launched bool, logPath string) bool {
	apkPath := s.Root.ImeAPK()
	if !contract.RegularFile(apkPath) {
		return false
	}
	if ok, why := s.HostChannel(launched, logPath); !ok {
		s.Log.Debugf("实例 %d 宿主输入法跳过: %s", i, why)
		return false
	}
	return s.SetupAPK(ctx, i, apkPath, 0)
}

// SetupNextHostIme is the new engine's setup. The new engine's socket belongs to the APK. Neither the classic
// emulator build nor a connected window is needed, including on a headless boot or a take-over.
func (s Service) SetupNextHostIme(ctx context.Context, i int) bool {
	apkPath := s.Root.ImeAPK()
	if !contract.RegularFile(apkPath) {
		return false
	}
	return s.SetupAPK(ctx, i, apkPath, NextMinVersion)
}

// SetupAPK installs one host IME APK under the minVersion and current step hooks.
func (s Service) SetupAPK(ctx context.Context, i int, apkPath string, minVersion int64) bool {
	man, err := apk.ReadManifest(apkPath)
	if err != nil || man == nil || man.Package != Package || man.VersionCode == 0 {
		s.Log.Warnf("实例 %d 宿主输入法没装: 读不出 %s 的包名和版本号", i, apkPath)
		return false
	}
	if minVersion > 0 && man.VersionCode < minVersion {
		s.Log.Infof("实例 %d 宿主输入法跳过：APK 版本号 %d 过低，新引擎的套接字通道需要 %d 或更高版本", i, man.VersionCode, minVersion)
		return false
	}
	if s.EmitProgress != nil {
		s.EmitProgress(i)
	}
	// hashed once per boot (about 20 KB); "" (unreadable) makes the same versionCode count as up to date
	g := s.GuestAt(ctx, i)
	var onInstall []func()
	if s.OnInstall != nil {
		onInstall = append(onInstall, s.OnInstall)
	}
	hash := FileSHA256(apkPath)
	if minVersion > 0 && root.NativeDarwin {
		if hash == "" || hash != DarwinIMESHA256 {
			return false
		}
		return run(s.Log, i, apkPath, man.VersionCode, minVersion, hash, g, false, onInstall...)
	}
	return Run(s.Log, i, apkPath, man.VersionCode, minVersion, hash, g, onInstall...)
}
