// Package approot manages per-app root access (KernelSU manager APK and allowlist revocation)
// on Next Google Play instances.
package approot

import (
	"context"
	"errors"
	"fmt"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// Status is separate from the classic engine's KernelSU switch.
type Status struct {
	Index            int    `json:"index"`
	Setting          string `json:"setting"`
	Enabled          bool   `json:"enabled"`
	Blocked          bool   `json:"blocked"`
	BootBlocked      bool   `json:"boot_blocked"` // the running boot has no KernelSU: nothing is taken back before the next one
	ManagerInstalled *bool  `json:"manager_installed"`
	CleanupPending   bool   `json:"cleanup_pending"`
	Unreadable       bool   `json:"unreadable"`
	SettingsInvalid  bool   `json:"settings_invalid"`
}

// GuestIO runs adb/shell commands against a target instance.
type GuestIO struct {
	Shell func(cmd string, timeout time.Duration) adb.Result
	ADB   func(timeout time.Duration, args ...string) adb.Result
}

// Keep the obligation to revoke beside the data disk, independent of TOML
// edits and manager restarts. A clone carries both the disk and this record.
// After rm, grants are still live until a different QEMU boots.
const (
	StateActive  = "active"
	StatePending = "pending"
	StateCleared = "cleared:"

	statusAdbTimeout   = 5 * time.Second
	nextInstallTimeout = 2 * time.Minute
)

// InstallError wraps an optional manager APK installation failure during boot.
type InstallError struct{ error }

func (e *InstallError) Unwrap() error { return e.error }

// Service manages Next app-root state and guest manager APK installation/removal on one root.
type Service struct {
	Root                *root.Root
	Log                 *logx.Logger
	RequireLifecycle    func() error
	Instance            func(i int) (*avd.Instance, error)
	ReadStatusInfo      func(ctx context.Context, i int) (status *Status, booted bool, err error)
	LockBridgeOperation func(i int) (*host.FileLock, error)
	WatchStartLock      func(i int) (*host.FileLock, error)
	NotCreated          func(i int, action string) error
	QemuOf              func(i int) (host.Process, bool, error)
	BootCompleted       func(ctx context.Context, i int, timeout time.Duration, reregister bool) bool
	BootRecordRootOff   func(i int, p *host.Process) bool
	GuestIOOf           func(ctx context.Context, i int) GuestIO
	QemuWindowedOf      func(i int, p host.Process) (bool, bool)
	ColdRestart         func(ctx context.Context, i int, window bool, expect *host.Process) error
}

// Supported reports whether the engine starts with the manager's KernelSU modules, which grant and take back access.
func Supported(rt engine.Runtime) bool { return rt.Setup == engine.SetupModules }

func (s *Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

// Path returns the state file beside the instance's data disk.
func Path(in *avd.Instance) string { return filepath.Join(in.Dir, "modavd-app-root.state") }

// Read reads the persisted app-root state for in ("" when absent).
func Read(in *avd.Instance) (string, error) {
	b, err := os.ReadFile(Path(in))
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(b), err
}

// Mark writes the persisted app-root state atomically.
func Mark(in *avd.Instance, state string) error {
	return contract.WriteFileReplace(Path(in), []byte(state), fmt.Sprint(os.Getpid()))
}

func (s *Service) blocked(cfg instsettings.Settings, i int, p *host.Process) bool {
	return cfg.NextKernelSU == "off" || (s.BootRecordRootOff != nil && s.BootRecordRootOff(i, p))
}

// StatusOf computes the app-root status for in, optionally probing the guest for the manager APK.
func (s *Service) StatusOf(ctx context.Context, in *avd.Instance, p *host.Process, probeManager bool) *Status {
	cfg, _ := instsettings.Load(in.Dir, nil)
	a := &Status{Index: in.Index, Setting: "auto", Enabled: cfg.NextAppRoot, Blocked: s.blocked(cfg, in.Index, p)}
	a.BootBlocked = s.BootRecordRootOff != nil && s.BootRecordRootOff(in.Index, p)
	if cfg.Source(instsettings.KeyNextAppRoot) == instsettings.File {
		a.Setting = map[bool]string{true: "on", false: "off"}[cfg.NextAppRoot]
	}
	state, err := Read(in)
	a.Unreadable = err != nil
	a.SettingsInvalid = cfg.Unreadable() || cfg.Invalid(instsettings.KeyNextAppRoot)
	// Invalid settings cannot turn an active grant into a revocation. They
	// also cannot erase a revocation recorded before the file became invalid.
	a.CleanupPending = !a.Unreadable && state != "" && (state != StateActive || !a.Enabled && !a.SettingsInvalid)
	if probeManager {
		s.probeManager(ctx, a)
	}
	return a
}

// Only an explicit app-root request asks Android about package installation.
// A failed probe is unknown, not evidence that the manager was removed.
func (s *Service) probeManager(ctx context.Context, a *Status) {
	if a != nil && (a.Enabled || a.CleanupPending || a.SettingsInvalid) {
		if present, err := managerPresent(s.GuestIOOf(ctx, a.Index)); err == nil {
			a.ManagerInstalled = &present
		}
	}
}

func identity(p host.Process) string {
	if p.PID == 0 || p.Created == 0 {
		return ""
	}
	return fmt.Sprintf("%d:%d", p.PID, p.Created)
}

func identityComplete(id string) bool {
	pid, created, ok := strings.Cut(id, ":")
	return ok && pid != "" && pid != "0" && created != "" && created != "0"
}

// SettleCleared confirms a completed revocation after a different QEMU boots,
// even if that boot has no KernelSU. It does not change any guest grants.
func (s *Service) SettleCleared(in *avd.Instance, p host.Process) (string, error) {
	state, err := Read(in)
	if err != nil {
		return state, err
	}
	now := identity(p)
	rec, ok := strings.CutPrefix(state, StateCleared)
	if !ok || now == "" || !identityComplete(rec) || rec == now {
		return state, nil
	}
	if err = os.Remove(Path(in)); err != nil {
		return state, err
	}
	s.log().Infof("实例 %d 已重启，应用 root 授权已撤销", in.Index)
	return "", nil
}

// Sync brings the app root state in line with the switch.
func (s *Service) Sync(ctx context.Context, in *avd.Instance, p host.Process, on, mayRestart bool) (bool, error) {
	state, err := s.SettleCleared(in, p)
	if err != nil {
		return false, err
	}
	now := identity(p)
	if rec, ok := strings.CutPrefix(state, StateCleared); ok {
		if on {
			s.log().Warnf("实例 %d 的应用 root 授权已清除，重启后再打开", in.Index)
		}
		return now != "" && rec == now && mayRestart && !on, nil
	}
	g := s.GuestIOOf(ctx, in.Index)
	if state != "" && (!on || state != StateActive) {
		if now == "" {
			s.log().Warnf("实例 %d 的应用 root 状态要重启才能确认，但读不到模拟器进程身份，这次不动", in.Index)
			return false, nil
		}
		if !mayRestart {
			s.log().Warnf("实例 %d 的应用 root 授权待撤销，重启后生效；这次接管运行中的实例，不自行重启", in.Index)
			return false, nil
		}
		if err = s.removeAppRoot(in.Index, g); err != nil {
			return false, err
		}
		if err = Mark(in, StateCleared+now); err != nil {
			return false, err
		}
		return true, nil
	}
	if on {
		if state == "" {
			if err = Mark(in, StateActive); err != nil {
				return false, err
			}
		}
		if err = s.installAppRoot(in.Index, g); err != nil {
			return false, &InstallError{err}
		}
	}
	return false, nil
}

// Run executes `modavd approot <i> on|off|auto|status`.
func (s *Service) Run(ctx context.Context, i int, action string) (*Status, error) {
	if err := s.RequireLifecycle(); err != nil {
		return nil, err
	}
	in, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	if !in.NextPlay() {
		return nil, errs.New(errs.Unsupported, "只有使用新引擎和 Google Play 系统镜像的实例支持授予应用超级用户权限")
	}
	if !Supported(in.Engine.Runtime()) {
		return nil, errs.New(errs.Unsupported, "Linux 和 macOS 上的实例暂不支持授予应用超级用户权限")
	}
	if action == "status" {
		a, booted, err := s.ReadStatusInfo(ctx, i)
		if err != nil {
			return nil, err
		}
		if a != nil && booted {
			if present, err := managerPresent(s.GuestIOOf(ctx, i)); err == nil {
				a.ManagerInstalled = &present
			}
		}
		return a, nil
	}
	value, ok := map[string]string{"on": "true", "off": "false", "auto": "auto"}[action]
	if !ok {
		return nil, errs.New(errs.InvalidArgument, "只能是 on、off、auto 或 status")
	}
	lock, err := s.LockBridgeOperation(i)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()
	start, err := s.WatchStartLock(i)
	if err != nil {
		return nil, err
	}
	defer start.Unlock()
	if err = s.NotCreated(i, "无法修改应用 root 设置"); err != nil {
		return nil, err
	}
	p, running, err := s.QemuOf(i)
	if err != nil {
		return nil, err
	}
	if running && !s.BootCompleted(ctx, i, statusAdbTimeout, true) {
		return nil, errs.New(errs.Busy, "请等实例开机完成后再修改应用 root 设置")
	}
	cfg, _ := instsettings.Load(in.Dir, nil)
	on := action == "on"
	if on && s.blocked(cfg, i, &p) {
		return nil, errs.New(errs.NotReady, "授予应用超级用户权限需要 KernelSU，请将 KernelSU 设置为开启或自动后重新开机")
	}
	path := instsettings.Path(in.Dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = instsettings.Template(in.Engine)
	} else if err != nil {
		return nil, err
	}
	updated, err := instsettings.WithNextAppRoot(data, value)
	if err != nil {
		return nil, errs.Wrap(errs.InvalidArgument, err, err.Error())
	}
	state, err := Read(in)
	if err != nil {
		return nil, err
	}
	if err = contract.WriteFileReplace(path, updated, fmt.Sprint(os.Getpid())); err != nil {
		return nil, err
	}
	if !on && (cfg.NextAppRoot || state == StateActive) {
		if err = Mark(in, StatePending); err != nil {
			return nil, err
		}
	}
	s.log().Infof("实例 %d 已设置 next_app_root = %s", i, value)
	if !running {
		s.log().Infof("实例 %d 已关机，下次开机应用 root 设置", i)
		return s.StatusOf(ctx, in, nil, false), nil
	}
	if s.BootRecordRootOff != nil && s.BootRecordRootOff(i, &p) {
		s.log().Warnf("待清除授权并重启，需带 KernelSU 开机")
		return s.StatusOf(ctx, in, &p, true), nil
	}
	restart, err := s.Sync(ctx, in, p, on, true)
	if err != nil {
		warning := errs.WrapCause(errs.CodeOf(err), err, "实例 %d 应用 root 设置尚未生效：%s", i)
		s.log().Warnf("%s", warning)
		s.log().Infof("%s", errs.LogText(warning))
		return nil, err
	}
	if restart {
		window, _ := s.QemuWindowedOf(i, p)
		start.Unlock()
		if err = s.ColdRestart(ctx, i, window, &p); err != nil {
			return nil, err
		}
	}
	return s.StatusOf(ctx, in, &p, true), nil
}
