package emu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/instsettings"
)

// AppRootStatus is separate from the classic engine's KernelSU switch.
type AppRootStatus struct {
	Index            int    `json:"index"`
	Setting          string `json:"setting"`
	Enabled          bool   `json:"enabled"`
	Blocked          bool   `json:"blocked"`
	ManagerInstalled *bool  `json:"manager_installed"`
	CleanupPending   bool   `json:"cleanup_pending"`
}

// Keep the obligation to revoke beside the data disk, independent of TOML
// edits and manager restarts. A clone carries both the disk and this record.
// After rm, grants are still live until a different QEMU boots.
const (
	appRootActive  = "active"
	appRootPending = "pending"
	appRootCleared = "cleared:"
)

func appRootPath(in *avd.Instance) string { return filepath.Join(in.Dir, "modavd-app-root.state") }

func readAppRoot(in *avd.Instance) (string, error) {
	b, err := os.ReadFile(appRootPath(in))
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(b), err
}

func markAppRoot(in *avd.Instance, state string) error {
	return writeFileReplace(appRootPath(in), []byte(state), fmt.Sprint(os.Getpid()))
}

func appRootBlocked(s instsettings.Settings, rec bootRecord, p *host.Process) bool {
	return s.NextKernelSU == "off" || p != nil && rec.names(*p) && rec.NextRootOff
}

func (m *Manager) appRootStatus(ctx context.Context, in *avd.Instance, p *host.Process, booted bool) *AppRootStatus {
	s, _ := instsettings.Load(in.Dir, nil)
	rec, _ := m.readBootRecord(in.Index)
	a := &AppRootStatus{Index: in.Index, Setting: "auto", Enabled: s.NextAppRoot, Blocked: appRootBlocked(s, rec, p)}
	if s.Source(instsettings.KeyNextAppRoot) == instsettings.File {
		a.Setting = map[bool]string{true: "on", false: "off"}[s.NextAppRoot]
	}
	state, err := readAppRoot(in)
	a.CleanupPending = err != nil || state != "" && (!a.Enabled || state != appRootActive)
	if booted {
		if present, err := managerPresent(m.guestIO(ctx, in.Index)); err == nil {
			a.ManagerInstalled = &present
		}
	}
	return a
}

// Only manager installation is optional during boot. Keep the underlying
// error and its advice available to interactive callers.
type appRootInstallError struct{ error }

func (e *appRootInstallError) Unwrap() error { return e.error }

func (m *Manager) syncAppRoot(ctx context.Context, in *avd.Instance, p host.Process, on bool) (bool, error) {
	state, err := readAppRoot(in)
	if err != nil {
		return false, err
	}
	cleared := fmt.Sprintf("%s%d:%d", appRootCleared, p.PID, p.Created)
	if strings.HasPrefix(state, appRootCleared) && state != cleared && p.PID != 0 {
		if err = os.Remove(appRootPath(in)); err != nil {
			return false, err
		}
		m.Log.Infof("实例 %d 已重启，应用 root 授权已撤销", in.Index)
		state = ""
	}
	g := m.guestIO(ctx, in.Index)
	if state != "" && (!on || state != appRootActive) {
		if err = m.removeAppRoot(in.Index, g); err != nil {
			return false, err
		}
		if err = markAppRoot(in, cleared); err != nil {
			return false, err
		}
		return true, nil
	}
	if on {
		// Record ownership before pm install, even if the adb reply gets lost.
		if state == "" {
			if err = markAppRoot(in, appRootActive); err != nil {
				return false, err
			}
		}
		if err = m.installAppRoot(in.Index, g); err != nil {
			return false, &appRootInstallError{err}
		}
	}
	return false, nil
}

var appRootRestart = (*Manager).coldRestart

// AppRoot uses the same start lock as boot setup. Release it before the
// normal stop/start path takes it again. The bridge lock serializes changes
// across that gap and prevents deletion or cloning during the operation.
func (m *Manager) AppRoot(ctx context.Context, i int, action string) (*AppRootStatus, error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	if !in.NextPlay() {
		return nil, errs.New(errs.Unsupported, "只有新引擎 Google Play 实例可以给应用 root")
	}
	if action == "status" {
		info, err := m.Info(ctx, i)
		if err != nil {
			return nil, err
		}
		return info.NextAppRoot, nil
	}
	value, ok := map[string]string{"on": "true", "off": "false", "auto": "auto"}[action]
	if !ok {
		return nil, errs.New(errs.InvalidArgument, "只能是 on、off、auto 或 status")
	}
	lock, err := m.lockBridgeOperation(i)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()
	start, err := m.watchStartLock(i)
	if err != nil {
		return nil, err
	}
	defer start.Unlock()
	if err = m.notCreated(i, "无法修改应用 root 设置"); err != nil {
		return nil, err
	}
	p, running, err := m.qemuOf(i)
	if err != nil {
		return nil, err
	}
	if running && !m.bootCompleted(ctx, i, statusAdbTimeout, true) {
		return nil, errs.New(errs.Busy, "请等实例开机完成后再修改应用 root 设置")
	}
	s, _ := instsettings.Load(in.Dir, nil)
	rec, _ := m.readBootRecord(i)
	on := action == "on"
	if on && appRootBlocked(s, rec, &p) {
		return nil, errs.New(errs.NotReady, "给应用 root 需要 KernelSU，请将 next_kernelsu 改为 on 或 auto 并重新开机")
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
	state, err := readAppRoot(in)
	if err != nil {
		return nil, err
	}
	if err = writeFileReplace(path, updated, fmt.Sprint(os.Getpid())); err != nil {
		return nil, err
	}
	if !on && (s.NextAppRoot || state == appRootActive) {
		if err = markAppRoot(in, appRootPending); err != nil {
			return nil, err
		}
	}
	m.Log.Infof("实例 %d 已设置 next_app_root = %s", i, value)
	if !running {
		m.Log.Infof("实例 %d 已关机，下次开机应用 root 设置", i)
		return m.appRootStatus(ctx, in, nil, false), nil
	}
	if rec.names(p) && rec.NextRootOff {
		m.Log.Warnf("待清除授权并重启，需带 KernelSU 开机")
		return m.appRootStatus(ctx, in, &p, true), nil
	}
	restart, err := m.syncAppRoot(ctx, in, p, on)
	if err != nil {
		m.Log.Warnf("实例 %d 应用 root 设置尚未生效：%v", i, err)
		return nil, err
	}
	if restart {
		window, _ := m.qemuWindowedOf(i, p)
		start.Unlock()
		if _, err = appRootRestart(m, ctx, i, StartOptions{Window: window, nextRestarted: true}, &p); err != nil {
			return nil, err
		}
	}
	return m.appRootStatus(ctx, in, &p, true), nil
}
