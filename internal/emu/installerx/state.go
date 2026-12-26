package installerx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/avd"
	emubridge "modavd/internal/emu/bridge"
	"modavd/internal/emu/contract"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/emu/overlay"
	"modavd/internal/errs"
	"modavd/internal/host"
)

func (s Service) bridgeMarker(i int) string {
	return filepath.Join(avd.Dir(s.Root, i), contract.WritableSystemMarker)
}

func (s Service) PendingPath(i int) string {
	return filepath.Join(avd.Dir(s.Root, i), PendingName)
}

func (s Service) ParkedPath(i int) string {
	return filepath.Join(avd.Dir(s.Root, i), ParkedMarker)
}

func (s Service) BackupRefPath(i int) string {
	return filepath.Join(avd.Dir(s.Root, i), BackupDir, BackupRef)
}

func (s Service) ParkMarker(i int) error {
	active, parked := s.bridgeMarker(i), s.ParkedPath(i)
	if _, err := os.Lstat(active); err != nil {
		if errors.Is(err, fs.ErrNotExist) && contract.RegularFile(parked) {
			return nil
		}
		return err
	}
	return host.MoveFileReplaceThrough(active, parked)
}

func (s Service) Pending(i int) bool {
	for _, path := range []string{s.PendingPath(i), s.ParkedPath(i)} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

func (s Service) StockRecoveryReady(i int) bool {
	for _, name := range contract.SystemOverlayFiles() {
		if _, err := os.Lstat(filepath.Join(avd.Dir(s.Root, i), name)); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return true
}

func (s Service) KeepsStock(i int) bool {
	meta := s.Root.InstanceMeta(i)
	if meta == nil {
		return false
	}
	stock, _ := meta.Get(avd.StockInstallerKey).BoolVal()
	return stock
}

// ArchiveOverlays runs with the bridge lock held. The pending marker stays in place across every move and through the
// stock boot, so an interruption can be retried without booting a partial archive.
func (s Service) ArchiveOverlays(ctx context.Context, i int) (string, error) {
	for _, kind := range []string{emubridge.TaskLock, "start", "stop", "create"} {
		unlock, ok, err := s.TryOperationLock(i, kind)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errs.WithDetails(errs.Newf(errs.Busy, "实例 %d 有操作正在进行，请等结束后重试", i),
				map[string]string{errs.Reason: "locked", errs.Lock: kind})
		}
		defer unlock()
	}
	if err := contract.CtxErr(ctx); err != nil {
		return "", err
	}
	if running, err := s.BridgeFindQemu(i); err != nil {
		return "", err
	} else if running {
		return "", RecoveryError(i, "true", ErrUnsafe).WithAdvice(OfflineAfterStop(i))
	}
	dir := avd.Dir(s.Root, i)
	ref := s.BackupRefPath(i)
	backupRoot := filepath.Dir(ref)
	backupRootInfo, err := os.Lstat(backupRoot)
	if !errors.Is(err, fs.ErrNotExist) && (err != nil || !backupRootInfo.IsDir()) {
		return "", errs.Wrap(errs.NotReady, err, "应用安装器的系统文件备份目录不可用")
	}
	var backup string
	if saved, err := os.ReadFile(ref); err == nil {
		id := string(saved)
		if len(id) < 8 || len(id) > 32 || strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
			return "", errs.New(errs.NotReady, "应用安装器的系统文件备份记录无效")
		}
		backup = filepath.Join(backupRoot, id)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", errs.Wrap(errs.NotReady, err, "无法读取应用安装器的系统文件备份记录")
	}
	var files []string
	for _, name := range contract.SystemOverlayFiles() {
		info, err := os.Lstat(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return backup, errs.Wrap(errs.NotReady, err, fmt.Sprintf("无法备份系统文件 %s", name)).WithOutput(err.Error())
		}
		if !info.Mode().IsRegular() {
			return backup, errs.Newf(errs.NotReady, "无法备份系统文件 %s：它不是普通文件", name)
		}
		files = append(files, name)
	}
	if len(files) == 0 {
		if backup == "" {
			return "", nil
		}
		info, err := os.Lstat(backup)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil || !info.IsDir() {
			return "", errs.Wrap(errs.NotReady, err, "应用安装器的系统文件备份目录不可用")
		}
		return backup, nil
	}
	if backup == "" {
		if backupRootInfo == nil {
			if err := os.Mkdir(backupRoot, 0o700); err != nil {
				return "", errs.Wrap(errs.Internal, err, "无法创建应用安装器的系统文件备份目录")
			}
		}
		id := overlay.NewRound()
		if err := emudisk.WriteRecoveryRecord(ref, id); err != nil {
			return "", errs.Wrap(errs.Internal, err, "无法记录应用安装器的系统文件备份目录")
		}
		backup = filepath.Join(backupRoot, id)
	}
	info, err := os.Lstat(backup)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(backup, 0o700); err != nil {
			return "", errs.Wrap(errs.Internal, err, "无法创建应用安装器的系统文件备份目录")
		}
	} else if err != nil || !info.IsDir() {
		return "", errs.Wrap(errs.NotReady, err, "应用安装器的系统文件备份目录不可用")
	}
	for _, name := range files {
		dst := filepath.Join(backup, name)
		if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
			return backup, errs.Wrap(errs.NotReady, err, "无法使用指定位置备份系统文件").WithOutput(dst)
		}
		if err := host.MoveFileReplaceThrough(filepath.Join(dir, name), dst); err != nil {
			if os.Remove(backup) == nil { // Remove only when no overlay has been moved yet.
				backup = ""
			}
			return backup, errs.Wrap(errs.Internal, err, fmt.Sprintf("无法备份系统文件 %s", name)).WithOutput(err.Error())
		}
	}
	return backup, nil
}

// Begin records the boot that can repair the mounted overlay and hides the writable-system marker from direct
// emulator launches before any guest files change. An empty boot ID is only used for offline recovery.
func (s Service) Begin(i int, bootID string) error {
	if s.Pending(i) {
		return ErrUnsafe
	}
	if err := os.Remove(s.BackupRefPath(i)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	p := s.PendingPath(i)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return ErrUnsafe
	}
	if err != nil {
		return err
	}
	_, writeErr := f.WriteString(bootID)
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err == nil && bootID != "" {
		err = s.ParkMarker(i)
	}
	if err != nil {
		if removeErr := os.Remove(p); removeErr != nil {
			return errors.Join(ErrUnsafe, err, removeErr)
		}
		return err
	}
	return nil
}

func (s Service) Finish(i int, restoreWritable bool) error {
	parked := s.ParkedPath(i)
	var err error
	if restoreWritable {
		if _, err = os.Lstat(parked); err == nil {
			err = host.MoveFileReplaceThrough(parked, s.bridgeMarker(i))
			if err != nil {
				return errors.Join(ErrUnsafe, err)
			}
		}
	} else {
		err = os.Remove(parked)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(ErrUnsafe, err)
	}
	if err := os.Remove(s.PendingPath(i)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(ErrUnsafe, err)
	}
	// The stock boot was verified and the guard is clear. A stale reference is also removed by Begin.
	if !restoreWritable {
		os.Remove(s.BackupRefPath(i))
	}
	return nil
}

func (s Service) PendingError(i int) error {
	if !s.Pending(i) {
		return nil
	}
	running := "unknown"
	if active, err := s.FindQemu(i); err == nil {
		if active {
			running = "true"
		} else {
			running = "false"
		}
	}
	return RecoveryError(i, running, ErrUnsafe)
}
