package disk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/host"
)

// KeyBackupPrefix marks a pre-repair copy. It is never a disk of a cloned instance.
const KeyBackupPrefix = ".modavd-root-move-original-"

// KeyOverlay is the writable Next key disk and the immutable raw image it
// depends on. The caller holds the instance start or create lock throughout.
type KeyOverlay struct {
	Path, Base, SHA256 string
	Run                func(context.Context, time.Duration, ...string) ([]byte, []byte, int, error)
}

func (k KeyOverlay) run(ctx context.Context, args ...string) ([]byte, error) {
	out, stderr, code, err := k.Run(ctx, DiskInfoTimeout, args...)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, errs.New(errs.PrecheckFailed, "无法为开机准备实例磁盘，没能识别原因").WithOutput(fmt.Sprintf("qemu-img %s (exit %d): %s", args[0], code, QemuImgFail(out, stderr)))
	}
	return out, nil
}

// Info reads only the overlay. Asking for the chain before repair would try
// to open a backing file that no longer exists.
func (k KeyOverlay) Info(ctx context.Context, path string) (*QemuImgInfoResult, error) {
	data, err := k.run(ctx, "info", "--output=json", path)
	if err != nil {
		return nil, err
	}
	return DecodeQemuImgInfo(data)
}

// Prepare verifies the raw image even when the overlay is already portable.
// A stale base cannot be opened for a normal rebase, so require the pinned
// raw bytes before -u and hold that file open through replacement.
func (k KeyOverlay) Prepare(ctx context.Context, before *QemuImgInfoResult, keepBackup bool) (string, error) {
	return k.prepare(ctx, before, keepBackup, false)
}

// CheckExternal verifies the immutable raw image without rewriting a
// working backing reference. Different Windows volumes have no relative path.
func (k KeyOverlay) CheckExternal(ctx context.Context, before *QemuImgInfoResult) error {
	_, err := k.prepare(ctx, before, false, true)
	return err
}
func (k KeyOverlay) prepare(ctx context.Context, before *QemuImgInfoResult, keepBackup, checkOnly bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	base, err := host.OpenStableRead(k.Base)
	if err != nil {
		return "", err
	}
	defer base.Close()
	fi, err := base.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() != before.VirtualSize ||
		before.Format != "qcow2" || before.BackingFilenameFmt != "raw" || len(before.Snapshots) != 0 {
		return "", errs.New(errs.PrecheckFailed, "实例的系统文件格式、容量或快照不符合迁移条件")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, base); err != nil {
		return "", err
	}
	if hex.EncodeToString(hash.Sum(nil)) != k.SHA256 {
		return "", errs.New(errs.PrecheckFailed, "实例的系统文件与原版系统不匹配，不能迁移")
	}
	if checkOnly {
		return "", nil
	}
	rel, err := filepath.Rel(filepath.Dir(k.Path), k.Base)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(before.BackingFilename) {
		if !avd.ManagedPathEqual(before.BackingFilename, rel) {
			return "", errs.New(errs.PrecheckFailed, "实例的系统文件与原版系统不匹配，不能迁移")
		}
		return "", nil
	}
	return k.replaceCopy(ctx, before, filepath.ToSlash(rel), keepBackup)
}

func (k KeyOverlay) replaceCopy(ctx context.Context, before *QemuImgInfoResult, rel string, keepBackup bool) (saved string, err error) {
	src, err := host.OpenStableRead(k.Path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	original, err := src.Stat()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(k.Path)
	stage, err := os.CreateTemp(dir, ".modavd-key-*.tmp")
	if err != nil {
		return "", err
	}
	defer os.Remove(stage.Name())
	defer stage.Close()
	var backup *os.File
	var out io.Writer = stage
	if keepBackup {
		backup, err = os.CreateTemp(dir, KeyBackupPrefix+"*.bak")
		if err != nil {
			return "", err
		}
		defer func() {
			if saved == "" {
				os.Remove(backup.Name())
			}
		}()
		defer backup.Close()
		out = io.MultiWriter(stage, backup)
	}
	if _, err := io.Copy(out, src); err != nil {
		return "", err
	}
	if backup != nil {
		if err := backup.Sync(); err != nil {
			return "", err
		}
		if err := backup.Close(); err != nil {
			return "", err
		}
	}
	if err := stage.Close(); err != nil {
		return "", err
	}
	copied, err := k.Info(ctx, stage.Name())
	if err != nil {
		return "", err
	}
	if copied.Format != before.Format || copied.VirtualSize != before.VirtualSize || copied.BackingFilename != before.BackingFilename ||
		copied.BackingFilenameFmt != before.BackingFilenameFmt || len(copied.Snapshots) != 0 {
		return "", errs.New(errs.PrecheckFailed, "准备期间实例的系统文件发生变化，请重试")
	}
	if _, err := k.run(ctx, "rebase", "-u", "-f", "qcow2", "-F", "raw", "-b", rel, stage.Name()); err != nil {
		return "", err
	}
	data, err := k.run(ctx, "info", "--backing-chain", "--output=json", stage.Name())
	if err != nil {
		return "", err
	}
	var chain []QemuImgInfoResult
	if json.Unmarshal(data, &chain) != nil || len(chain) != 2 || chain[0].Format != "qcow2" ||
		chain[0].BackingFilenameFmt != "raw" || chain[0].BackingFilename != rel ||
		chain[0].VirtualSize != before.VirtualSize || chain[1].Format != "raw" || chain[1].VirtualSize != before.VirtualSize {
		return "", errs.New(errs.PrecheckFailed, "实例的系统文件副本未通过校验，未替换原文件")
	}
	if _, err := k.run(ctx, "check", "-f", "qcow2", stage.Name()); err != nil {
		return "", err
	}
	if err := SyncFile(stage.Name()); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := src.Close(); err != nil {
		return "", err
	}
	if current, err := os.Lstat(k.Path); err != nil || !os.SameFile(current, original) ||
		current.Size() != original.Size() || !current.ModTime().Equal(original.ModTime()) {
		return "", errs.New(errs.PrecheckFailed, "准备期间实例的系统文件发生变化，请重试")
	}
	if err := host.ReplaceFileDurable(stage.Name(), k.Path); err != nil {
		return "", err
	}
	if backup != nil {
		return backup.Name(), nil
	}
	return "", nil
}
