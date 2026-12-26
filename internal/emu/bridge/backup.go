package bridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/emu/precheck"
	"modavd/internal/errs"
	"modavd/internal/host"
)

func fileHash(ctx context.Context, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fs.ErrInvalid
	}
	f, err := host.OpenStableRead(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, cancelReader{ctx, f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func DiscardBackup(instanceDir string) {
	dir := filepath.Join(instanceDir, BackupDir)
	// On Windows a just-closed file can still prevent directory removal.
	// Retry only after a failed cleanup. Never recurse or remove unknown
	// files. A persistent failure is retried on the next normal boot.
	for _, delay := range [...]time.Duration{0, 10 * time.Millisecond, 30 * time.Millisecond, 80 * time.Millisecond} {
		if delay > 0 {
			time.Sleep(delay)
		}
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
			return
		}
		if err != nil {
			continue
		}
		os.Remove(filepath.Join(dir, "restore.tmp"))
		os.Remove(filepath.Join(dir, "parked-marker"))
		for _, name := range contract.SystemOverlayFiles() {
			os.Remove(filepath.Join(dir, name))
		}
		os.Remove(dir)
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			return
		}
	}
}

func CaptureBackup(ctx context.Context, dir, payload string, diskFree func(string) (uint64, error)) (*Snapshot, error) {
	backup := filepath.Join(dir, BackupDir)
	DiscardBackup(dir)
	if err := os.Mkdir(backup, 0700); err != nil {
		return nil, err
	}
	config, err := avd.ReadIni(filepath.Join(dir, "config.ini"))
	if err != nil {
		return nil, err
	}
	_, configured := config.Get("hw.gltransport")
	snap := &Snapshot{Payload: payload, Files: map[string]string{}, MissingTransport: !configured}
	// Leave room for the next cold boot and the largest temporary restore copy.
	var total, largest uint64
	for _, name := range contract.SystemOverlayFiles() {
		src := filepath.Join(dir, name)
		fi, err := os.Lstat(src)
		if name == "vendor.img.qcow2" && errors.Is(err, fs.ErrNotExist) {
			snap.Files[name] = "absent"
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() || fi.Size() == 0 && name != contract.WritableSystemMarker {
			return nil, fs.ErrInvalid
		}
		total += uint64(fi.Size())
		largest = max(largest, uint64(fi.Size()))
		source, err := host.OpenStableRead(src)
		if err != nil {
			return nil, err
		}
		defer source.Close()
	}
	free, err := diskFree(dir)
	if err != nil {
		return nil, err
	}
	if free < total+max(precheck.MinFreeDiskGBToBoot<<30, largest)+emudisk.CompactSpaceSlack {
		return nil, errs.New(errs.PrecheckFailed, "磁盘空间不足以备份和恢复执行桥")
	}
	buf := make([]byte, 1024*1024)
	for _, name := range contract.SystemOverlayFiles() {
		if snap.Files[name] == "absent" {
			continue
		}
		src, dst := filepath.Join(dir, name), filepath.Join(backup, name)
		if err := emudisk.CopyFileSync(ctx, src, dst, buf, func(int64) {}); err != nil {
			return nil, err
		}
		hash, err := fileHash(ctx, dst)
		if err != nil {
			return nil, err
		}
		snap.Files[name] = hash
	}
	return snap, nil
}

// Restore requires the existing Manager to hold the instance's bridge,
// start, stop, create and guest locks and to reject a running instance.
// Pinning the active disk and validating every backup remain mandatory here.
func RestoreBackup(ctx context.Context, i int, dir string, automatic bool,
	pendingError func() error, restoreTransport func() error,
) (*Snapshot, error) {
	backup := filepath.Join(dir, BackupDir)
	invalid := errs.New(errs.NotReady, "执行桥备份缺失或校验失败，未能恢复").
		WithAdvice(fmt.Sprintf("请先备份实例。若要保留当前系统覆盖层，关机后运行 modavd bridge %d keep-current。会带窗口开机，核对执行桥成功后才清除恢复记录和临时备份。", i))
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil, invalid
	}
	snap := Read(dir)
	if snap == nil {
		return nil, invalid
	}
	if automatic && !snap.Retry {
		return nil, pendingError()
	}
	// A process scan can miss a direct emulator launch. Pin the active data
	// disk against writers before touching the marker, config or system files.
	disk, err := host.OpenStableRead(filepath.Join(dir, "userdata-qemu.img.qcow2"))
	if err == nil {
		defer disk.Close()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, errs.Wrap(errs.Busy, err, fmt.Sprintf("请先正常关闭实例 %d，再恢复执行桥", i))
	}
	if fi, err := os.Lstat(backup); err != nil || !fi.IsDir() {
		return nil, invalid
	}
	// Preflight every file before touching any active overlay. Only use fixed names.
	for _, name := range contract.SystemOverlayFiles() {
		if name == "vendor.img.qcow2" && snap.Files[name] == "absent" {
			if fi, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) && (err != nil || !fi.Mode().IsRegular()) {
				return nil, invalid
			}
			continue
		}
		hash, err := fileHash(ctx, filepath.Join(backup, name))
		if err != nil || hash != snap.Files[name] {
			return nil, invalid
		}
	}
	// Direct emulator launches do not take Manager locks. A missing marker keeps
	// them off writable overlays until all files are restored, even after a crash.
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	if snap.Retry || snap.RetryBoot || snap.PreviousQemu != 0 {
		snap.Retry, snap.RetryBoot, snap.PreviousQemu = false, false, 0
		if err := snap.Save(dir); err != nil {
			return nil, err
		}
	}
	if err := host.MoveFileReplaceThrough(filepath.Join(dir, contract.WritableSystemMarker), filepath.Join(backup, "parked-marker")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if snap.MissingTransport {
		if err := restoreTransport(); err != nil {
			return nil, err
		}
	}
	buf := make([]byte, 1024*1024)
	tmp := filepath.Join(backup, "restore.tmp")
	defer os.Remove(tmp)
	for _, name := range []string{"system.img.qcow2", "vendor.img.qcow2", contract.WritableSystemMarker} {
		if name == "vendor.img.qcow2" && snap.Files[name] == "absent" {
			// A writable boot can create a vendor overlay that did not exist on
			// this old instance. Park it even on a retry after a failed restore boot.
			if err := host.MoveFileReplaceThrough(filepath.Join(dir, name), filepath.Join(backup, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			continue
		}
		os.Remove(tmp)
		if err := emudisk.CopyFileSync(ctx, filepath.Join(backup, name), tmp, buf, func(int64) {}); err != nil {
			return nil, err
		}
		if hash, err := fileHash(ctx, tmp); err != nil || hash != snap.Files[name] {
			return nil, invalid
		}
		if err := contract.CtxErr(ctx); err != nil {
			return nil, err
		}
		if err := host.MoveFileReplaceThrough(tmp, filepath.Join(dir, name)); err != nil {
			return nil, errs.Wrap(errs.Internal, err, "无法还原实例的系统文件，实例状态不确定").WithAdvice(UpdateAdvice(i, ""))
		}
	}
	return snap, nil
}

type cancelReader struct {
	ctx context.Context
	r   io.Reader
}

func (r cancelReader) Read(p []byte) (int, error) {
	if err := contract.CtxErr(r.ctx); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
