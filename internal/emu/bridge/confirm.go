package bridge

import (
	"context"

	"modavd/internal/errs"
	"modavd/internal/host"
)

type BootEvidence struct {
	Launched bool
	Process  host.Process
}

// ConfirmationEffects are bound to the instance whose bridge and startup locks
// the caller holds. Boot must run without installing another bridge.
type ConfirmationEffects struct {
	Boot          func(context.Context) (BootEvidence, error)
	Probe         func(context.Context, host.Process) (string, error)
	Commit        func(string) error
	DiscardBackup func()
}

// Confirm verifies an updated payload using the boot already selected by the
// caller. An old or partially observed result must not clear the recovery record.
func Confirm(ctx context.Context, i int, dir string, snap *Snapshot, ready, retry bool, fx ConfirmationEffects) error {
	if !ready {
		return RecoveryError(i, errs.New(errs.NotReady, "执行桥开机标记或系统覆盖层缺失，请从实例备份恢复"), "")
	}
	if snap.Retry || snap.RetryBoot {
		snap.Retry, snap.RetryBoot = false, false
		if err := snap.Save(dir); err != nil {
			return RecoveryError(i, err, "")
		}
	}
	boot, err := fx.Boot(ctx)
	if err != nil {
		if retry {
			return snap.BootFailure(ctx, dir, i, err, "")
		}
		return RecoveryError(i, err, "")
	}
	if !boot.Launched && (!retry || snap.PreviousQemu == 0 || boot.Process.Created <= snap.PreviousQemu) {
		err := errs.Newf(errs.Busy, "请先正常关闭实例 %d，再开机核对更新后的执行桥", i)
		if retry {
			snap.RetryBoot = true
			if e := snap.Save(dir); e != nil {
				return RecoveryError(i, e, "")
			}
			return RetryError(i, err, "")
		}
		return err
	}
	id, err := fx.Probe(ctx, boot.Process)
	if err != nil {
		if retry {
			return snap.BootFailure(ctx, dir, i, err, "")
		}
		return RecoveryError(i, err, "")
	}
	// Only an explicit keep-current may also accept the complete previous payload.
	if id != snap.Payload && (retry || id != snap.Previous) {
		return RecoveryError(i, errs.Newf(errs.NotReady, "实例 %d 冷启动后未能确认执行桥文件与更新一致", i), "")
	}
	if err := fx.Commit(id); err != nil {
		return RecoveryError(i, err, "")
	}
	fx.DiscardBackup()
	return nil
}

type RestoreConfirmation struct {
	Boot          func(context.Context) (BootEvidence, error)
	ReadPrevious  func(context.Context) string
	Commit        func(string) error
	DiscardBackup func()
}

// ConfirmRestored requires a new boot plus the complete earlier payload before
// publishing the hold record. Failed confirmation leaves the backup intact.
func ConfirmRestored(ctx context.Context, i int, snap *Snapshot, fx RestoreConfirmation) error {
	boot, err := fx.Boot(ctx)
	if err != nil {
		return RecoveryError(i, err, "")
	}
	if !boot.Launched || fx.ReadPrevious(ctx) != snap.Previous {
		return RecoveryError(i, errs.Newf(errs.NotReady, "实例 %d 未能确认恢复后的执行桥已加载", i), "")
	}
	if err := fx.Commit("hold " + snap.Payload); err != nil {
		return errs.Wrap(errs.Internal, err, "未能保存执行桥恢复结果").WithAdvice(UpdateAdvice(i, ""))
	}
	fx.DiscardBackup()
	return nil
}
