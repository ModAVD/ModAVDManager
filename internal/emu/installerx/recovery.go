package installerx

import (
	"context"
	"fmt"
	"os"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/provision"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/jsonord"
)

// RecoverGuest runs under the bridge lock. A pending offline guest boots stock after its overlays are saved.
func (s Service) RecoverGuest(ctx context.Context, i int, res RecoveryResult, running bool) (*RecoveryResult, error) {
	keepStock := res.Action == KeepStockAction
	if keepStock && running {
		return nil, errs.New(errs.NotReady, "保留原版应用安装器需要先正常关机并备份旧系统覆盖层")
	}
	pending := s.Pending(i)
	if !running && pending && !keepStock {
		var err error
		res.OverlayBackupDir, err = s.ArchiveOverlays(ctx, i)
		if err == nil {
			_, err = s.RecoverFromStock(ctx, i, &res)
		}
		if err != nil {
			if res.OverlayBackupDir != "" {
				err = errs.WithDetail(err, errs.InstallerOverlayBackupDir, res.OverlayBackupDir)
			}
			return nil, err
		}
		return &res, nil
	}
	if !running && (!s.StockRecoveryReady(i) || s.LockHeld(i, "create")) {
		if keepStock {
			return nil, errs.New(errs.NotReady, "保留原版应用安装器需要先正常关机并备份旧系统覆盖层")
		}
		err := RecoveryError(i, "false", ErrUnsafe)
		if !pending {
			err.WithAdvice(ManualRecovery(i))
		}
		return nil, err
	}
	if !running {
		if !pending {
			if err := s.Begin(i, ""); err != nil {
				return nil, err
			}
		}
		return s.RecoverFromStock(ctx, i, &res)
	}
	if !pending && !contract.RegularFile(s.bridgeMarker(i)) {
		res.ExitCode = 0
		res.Message = "没有待恢复的应用安装器部署"
		return &res, nil
	}

	_, bootID, _ := s.GuestBoot(ctx, i)
	if !contract.IsBootID(bootID) {
		if !pending {
			return nil, RecoveryError(i, "true", ErrUnsafe).
				WithAdvice(fmt.Sprintf("读不到客体开机编号。如果客体仍无响应，请先关机。%s", ManualRecovery(i)))
		}
		return nil, RecoveryError(i, "true", ErrUnsafe).
			WithAdvice(fmt.Sprintf("读不到客体开机编号。如果 adb 恢复连接，可重试原地恢复。如果客体仍无响应，%s", OfflineAfterStop(i)))
	}
	if pending {
		saved, err := os.ReadFile(s.PendingPath(i))
		if err != nil || string(saved) != bootID {
			return nil, RecoveryError(i, "true", ErrUnsafe).
				WithAdvice(fmt.Sprintf("当前客体与部署时的开机不同。%s", OfflineAfterStop(i)))
		}
		// The process may have stopped after recording this boot, before it hid the writable-system marker.
		if err := s.ParkMarker(i); err != nil {
			return nil, RecoveryError(i, "true", err)
		}
	} else if err := s.Begin(i, bootID); err != nil {
		return nil, err
	}
	if err := s.RecoverHook(ctx, i, "recover", bootID); err != nil {
		return nil, RecoveryError(i, "true", err)
	}
	if err := s.Finish(i, true); err != nil {
		return nil, RecoveryError(i, "true", err)
	}
	s.Shell(ctx, i, "su 0 rm -rf "+GuestDir, 0)
	res.ExitCode = 0
	res.Message = "应用安装器状态已验证，可以正常关机和开机"
	res.Installed = s.GuestBridge(ctx, i) == BridgeProp
	return &res, nil
}

func (s Service) RecoverFromStock(ctx context.Context, i int, res *RecoveryResult) (*RecoveryResult, error) {
	launched, warnings, err := s.StartStockRecovery(ctx, i)
	if err != nil {
		e := errs.As(err)
		return nil, errs.WithDetail(errs.Wrap(e.Code, err, e.Message).
			WithAdvice(fmt.Sprintf("若实例仍在运行，先正常关机，再执行 modavd bridge %d %s", i, res.Action)),
			errs.Reason, UnsafeReason)
	}
	if !launched {
		return nil, RecoveryError(i, "true", ErrUnsafe)
	}
	res.Warnings = append(res.Warnings, warnings...)
	recoveryErr := ErrUnsafe
	_, bootID, _ := s.GuestBoot(ctx, i)
	if contract.IsBootID(bootID) {
		recoveryErr = s.RecoverHook(ctx, i, "recover-stock", bootID)
	}
	if recoveryErr == nil {
		s.Shell(ctx, i, "su 0 rm -rf "+GuestDir, 0)
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), provision.SetupStopTimeout)
	defer cancel()
	if err := s.StopBridge(stopCtx, i, res); err != nil {
		return nil, err
	}
	if recoveryErr != nil {
		return nil, RecoveryError(i, "false", recoveryErr)
	}
	if res.Action == KeepStockAction {
		if err := s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
			meta.Set(avd.StockInstallerKey, jsonord.NewBool(true))
			return nil
		}); err != nil {
			return nil, RecoveryError(i, "false", err).
				WithAdvice(fmt.Sprintf("重新执行 modavd bridge %d keep-stock-installer 保存应用安装器选项", i))
		}
	}
	if err := s.Finish(i, false); err != nil {
		return nil, RecoveryError(i, "false", err)
	}
	res.ExitCode = 0
	res.Stopped = true
	res.Message = "已验证原版应用安装器，下次开机可重新部署执行桥和应用安装器"
	if s.KeepsStock(i) {
		res.Message = "已验证并保留原版应用安装器，下次开机仍可重新部署执行桥"
	}
	if res.OverlayBackupDir != "" {
		res.Message = fmt.Sprintf("%s。确认原版安装器和 Google Play 商店等功能正常后，可以删除备份目录", res.Message)
	}
	return res, nil
}

func (s Service) RunRecovery(ctx context.Context, i int, action, bootID string) error {
	remote, ok := s.PushGuestScript(ctx, i, guest.InstallerX)
	if !ok {
		return ErrUnsafe
	}
	reply := s.Su(ctx, i, "sh "+remote+" "+action+" "+GuestDir+" "+bootID, ScriptTimeout)
	if reply.Code != 0 || ParseResult(reply.Out) != "safe" {
		s.Log.Warnf("实例 %d 恢复应用安装器失败: %s", i, resultDetail(reply))
		return ErrUnsafe
	}
	for _, line := range contract.OutputLines(reply.Out) {
		if strings.TrimSpace(line) == "PROTECTION cleanup-unverified" {
			s.Log.Warnf("实例 %d 无法确认 InstallerX 的防停用覆盖已移除", i)
			break
		}
	}
	return nil
}
