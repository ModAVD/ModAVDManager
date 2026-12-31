package disk

import (
	"errors"
	"os"
	"path/filepath"

	"modavd/internal/errs"
	"modavd/internal/host"
)

const compactRecoveryAdvice = "请保持关机，备份整个实例目录并核对原盘和 .cmp 副本。确认数据可用后再移走 .cmp.keep 标记"

// CheckCompactRecovery protects disputed copies from the normal cleanup of interrupted conversions.
func CheckCompactRecovery(tmp string) error {
	_, err := os.Lstat(tmp + ".keep")
	if os.IsNotExist(err) {
		return nil
	}
	e := errs.New(errs.Busy, "上次整理后的数据盘需要核对").WithAdvice(compactRecoveryAdvice).WithOutput(tmp)
	if err != nil {
		e.WithOutput(err.Error())
	}
	return errs.WithDetail(e, errs.Reason, CompactImageChanged)
}

func preserveCompactCopy(tmp string, cause error) error {
	e := errs.As(cause).WithAdvice(compactRecoveryAdvice).WithOutput(tmp)
	marker := tmp + ".keep"
	_, err := os.Lstat(marker)
	if os.IsNotExist(err) {
		err = WriteRecoveryRecord(marker, CompactImageChanged)
	}
	if err != nil {
		e.WithAdvice("无法标记需要保留的副本，请勿开机或重试整理。请先备份整个实例目录").WithOutput(err.Error())
	}
	return e
}

// WriteRecoveryRecord flushes recovery state before any overlay is moved or changed.
func WriteRecoveryRecord(ref, id string) error {
	f, err := os.CreateTemp(filepath.Dir(ref), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.WriteString(id)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	return host.MoveFileReplaceThrough(f.Name(), ref)
}
