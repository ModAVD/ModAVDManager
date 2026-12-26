package emu

import (
	"context"
	"errors"
	"fmt"
	emuboot "modavd/internal/emu/boot"
	emubridge "modavd/internal/emu/bridge"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/emu/guestfix"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
)

// updateBridge is the last step of a start that launched an instance with the bridge (Start calls it when the install
// step had nothing to do). When the guest's files are not the package's payload (guestBridgeID: the package was
// updated since), the script's install replaces the files that differ (each is pushed under a temporary name, checked
// against the payload's hash and renamed into place), and one cold boot (same window and timeout, without the bridge
// step: it is the start's last boot) loads them. Decided under the bridge lock: another modavd holding it is installing or updating already.
//
// The files the guest has keep working, so the update waits for a later start while an install holds the guest lock
// or an app is in the foreground once the setup is done (someone began to use the instance meanwhile; the update
// restarts adbd and boots cold). A failed script is a warning only when the guest files are unchanged.
func (m *Manager) updateBridge(ctx context.Context, i int, opt StartOptions, res *StartResult) (*StartResult, error) {
	lock, ok, err := m.takeBridgeLock(i, opt.bridgeBoot)
	if err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("实例 %d 的执行桥锁文件打不开，这次不看执行桥要不要更新: %v", i, err))
		return res, nil
	}
	if !ok {
		m.Log.Debugf("实例 %d 的执行桥锁在别的 modavd 手里（它在装或在更新），这次不看执行桥要不要更新", i)
		return res, nil
	}
	r, err := m.updateBridgeLocked(ctx, i, opt, res)
	m.discardUnusedBridgeBackup(i)
	lock.Unlock()
	// the instance in the result was read under this lock: the update is over now
	if r != nil && r.Instance.Busy == "bridging" {
		r.Instance.Busy = emuboot.BusyOf(m.stopping(i), false, false)
	}
	return r, err
}

func (m *Manager) updateBridgeLocked(ctx context.Context, i int, opt StartOptions,
	res *StartResult) (*StartResult, error) {
	id := m.bridgePayloadID()
	before := bridgeGuestIDHook(m, ctx, i, false)
	bridgeStale := id != "" && before != "" && before != id
	snap := res.bridgeSnapshot
	dir := avd.Dir(m.Root, i)
	checked := filepath.Join(dir, emubridge.CheckedFile)
	if snap != nil && before == snap.Payload {
		// This cache only avoids a copy. A guest hash mismatch always invalidates it.
		_ = emudisk.WriteRecoveryRecord(checked, snap.Payload)
	}
	if bridgeStale {
		last, _ := os.ReadFile(checked)
		if string(last) == "hold "+id {
			bridgeStale = false
		} else if snap == nil || snap.Payload != id {
			if string(last) == id {
				_ = os.Remove(checked)
			}
			res.Warnings = append(res.Warnings, fmt.Sprintf("实例 %d 没有本次开机的执行桥备份，下次开机再更新", i))
			bridgeStale = false
		}
	}
	installerStale := installerXOutdatedHook(m, ctx, i)
	if !bridgeStale && !installerStale {
		return res, nil
	}
	col := &logx.Collector{}
	mm := m.withLog(col.Sink())
	if b, blocked := mm.bridgeUpdateBlocked(ctx, i); blocked {
		detail := ""
		if b.Detail != "" {
			detail = "（" + b.Detail + "）"
		}
		if bridgeStale {
			mm.Log.Warnf("实例 %d 的执行桥文件和根目录里的载荷不一样，但%s%s；更新要冷启动一次，这次先不更新，"+
				"下次由 modavd 或管理器开机时再更新", i, b.What, detail)
		} else {
			mm.Log.Warnf("实例 %d 的应用安装器需要更新，但%s%s；下次由 modavd 或管理器开机时再更新", i, b.What, detail)
		}
		res.Warnings = append(res.Warnings, col.Messages()...)
		return res, nil
	}
	needRestart := false
	var logFile string
	if bridgeStale {
		mm.Log.Infof("ModAVD 实例 %d 的执行桥文件和根目录里的载荷不一样（多半是更新过 ModAVD 包）：现在更新，之后冷启动一次", i)
		if opt.Progress != nil {
			opt.Progress(Progress{Step: "bridge", Message: fmt.Sprintf("实例 %d 更新 arm64 执行桥", i), Done: 0,
				Total: progressTotal})
		}
		snap.Retry = snap.Previous == ""
		snap.Previous = before
		pending := filepath.Join(dir, emubridge.PendingFile)
		if err := snap.Save(dir); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("实例 %d 保存执行桥备份记录失败，下次开机再更新：%v", i, err))
			return res, nil
		}
		run, err := bridgeScript(mm, ctx, i, "install", false)
		logFile = run.LogFile
		if err != nil || run.Code != 0 || strings.Contains(run.Last, "什么都没改") {
			// A failed install can already have renamed some or all of the files.
			// Release the backup only if we can prove that the guest did not change.
			after := bridgeGuestIDHook(mm, ctx, i, false)
			noop := err == nil && run.Code == 0
			if after != before && !(noop && after == id) {
				if err == nil {
					err = errs.Newf(errs.NotReady, "实例 %d 的执行桥更新结果无法确认（退出码 %d）", i, run.Code)
				}
				return nil, emubridge.RecoveryError(i, err, logFile)
			}
			if e := os.Remove(pending); e != nil {
				return nil, errs.Wrap(errs.Internal, e, "无法清除执行桥备份记录")
			}
			switch {
			case errs.CodeOf(err) == errs.Canceled:
				return nil, err
			case err != nil:
				mm.Log.Warnf("实例 %d 没更新上执行桥，下次开机再试: %v", i, err)
			case run.Code != 0:
				mm.Log.Warnf("实例 %d 没更新上执行桥（退出码 %d：%s），下次开机再试；日志 %s", i, run.Code, run.Last, run.LogFile)
			}
		} else {
			snap.Retry = false
			snap.PreviousQemu = res.qemu.Created
			if err := snap.Save(dir); err != nil {
				return nil, emubridge.RecoveryError(i, err, logFile)
			}
			opt.bridgeRecovery = true
			needRestart = true
		}
	}
	if installerStale {
		changed, ierr := installerXInstallHook(mm, ctx, i)
		if ierr != nil {
			if errors.Is(ierr, errInstallerXUnsafe) {
				mm.Log.Warnf("实例 %d 应用安装器部署未能确认安全: %v", i, ierr)
				return res, installerXRecoveryError(i, "true", ierr)
			}
			if errs.OutputOf(ierr) != "" {
				mm.Log.Infof("%s", errs.LogText(ierr))
			}
			mm.Log.Warnf("实例 %d 没装上应用安装器 InstallerX-Revived，下次开机再试: %v", i, ierr)
		} else if changed {
			mm.Log.Infof("实例 %d 已写入应用安装器 InstallerX-Revived，随本次冷启动生效", i)
			needRestart = true
		}
	}
	if needRestart {
		if err := opt.bridgeBoot.restart(); err != nil {
			if opt.bridgeRecovery {
				return nil, snap.BootFailure(ctx, dir, i, err, logFile)
			}
			return nil, err
		}
		r2, err := m.bridgeRestart(ctx, i, opt)
		if err != nil {
			res.Warnings = append(res.Warnings, col.Messages()...)
			if !opt.bridgeRecovery || m.installerXPending(i) {
				return nil, err
			}
			failure := errs.Wrap(errs.CodeOf(err), err, fmt.Sprintf("实例 %d 更新执行桥后关机再开机失败: %v", i, errs.As(err).Message)).WithAdvice(errs.As(err).Advice)
			return nil, snap.BootFailure(ctx, dir, i, failure, logFile)
		}
		r2.Warnings = append(res.Warnings, r2.Warnings...)
		res = r2
		if opt.bridgeRecovery {
			installed, err := mm.probeUpdatedBridge(ctx, i, r2.qemu)
			if err != nil {
				return nil, snap.BootFailure(ctx, dir, i, err, logFile)
			}
			if !r2.Launched || installed != snap.Payload {
				return nil, emubridge.RecoveryError(i, errs.Newf(errs.NotReady, "实例 %d 冷启动后未能确认执行桥文件与更新一致", i), logFile)
			}
			if err := m.finishBridgeUpdate(i, snap.Payload); err != nil {
				return nil, errs.Wrap(errs.Internal, err, "未能保存执行桥更新结果").WithAdvice(emubridge.UpdateAdvice(i, logFile))
			}
			mm.Log.Infof("实例 %d 的执行桥已更新", i)
		}
	}
	res.Warnings = append(res.Warnings, col.Messages()...)
	return res, nil
}

// bridgeUpdateBlocked: an install holds the guest lock or an app is in the foreground (the rules of owedMountGate,
// checked once; nothing stays held), so the update, which restarts adbd and boots cold, waits.
func (m *Manager) bridgeUpdateBlocked(ctx context.Context, i int) (guestfix.MountBlocker, bool) {
	l, free, err := host.TryLock(m.guestLockPath(i))
	if err != nil || !free {
		return guestfix.InstallBlocker(err), true
	}
	l.Unlock()
	if allowed, front := guestfix.MountAllowed(m.shell(ctx, i, guestfix.ForegroundProbeScript, 0).Out); !allowed {
		return guestfix.ForegroundBlocker(front), true
	}
	return guestfix.MountBlocker{}, false
}
