// Package bridgejournal stores the evidence of an execution bridge update in progress.
package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/disk"
	"modavd/internal/errs"
)

// Only system overlays and the marker belong here. Never roll back userdata or instance settings.
// The pending record is published before the script can change the guest and removed only after
// a successful cold boot. Restore copies from it, so even an interrupted second restore is safe.
const (
	BackupDir      = "modavd-bridge-backup"
	PendingFile    = "modavd-bridge-recovery.json"
	CheckedFile    = "modavd-bridge-checked"
	RecoveryReason = "bridge_update_recovery"
)

type Snapshot struct {
	Retry            bool              `json:"retry,omitempty"`         // the install script has not yet reported a result
	RetryBoot        bool              `json:"retry_boot,omitempty"`    // install succeeded; allow one boot without reinstalling
	PreviousQemu     uint64            `json:"previous_qemu,omitempty"` // creation time before the install
	MissingTransport bool              `json:"missing_transport,omitempty"`
	Previous         string            `json:"previous"`
	Payload          string            `json:"payload"`
	Files            map[string]string `json:"files"`
}

func Pending(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, PendingFile))
	return !errors.Is(err, fs.ErrNotExist)
}

func Read(dir string) *Snapshot {
	pending := filepath.Join(dir, PendingFile)
	if fi, err := os.Lstat(pending); err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return nil
	}
	data, err := os.ReadFile(pending)
	var snap Snapshot
	if err != nil || json.Unmarshal(data, &snap) != nil || !IsDigest(snap.Payload) || !IsDigest(snap.Previous) || snap.Retry && snap.RetryBoot {
		return nil
	}
	return &snap
}

func (s *Snapshot) Save(dir string) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return disk.WriteRecoveryRecord(filepath.Join(dir, PendingFile), string(data))
}

func UpdateAdvice(i int, logFile string) string {
	s := fmt.Sprintf("若实例仍在运行，请先正常关机。然后在管理器中打开实例 %d 的「更多操作」，选择「恢复更新前的执行桥」，或运行 modavd bridge %d restore。", i, i)
	return bridgeLogAdvice(s, logFile)
}

func bridgeLogAdvice(s, logFile string) string {
	if logFile != "" {
		s += "\n"
		s += "执行桥脚本的日志：" + logFile
	}
	return s
}

// Never infer a host failure from message text, a generic timeout or a failed
// verification. WHPX denial can surface as a timeout with a specific reason.
func RetryableBootFailure(err error) bool {
	switch errs.DetailsOf(err)[errs.Reason] {
	case "stopped", "canceled", "port_in_use", "port_other_root", "window_mismatch", errs.HypervisorAccessDenied:
		return true
	}
	switch errs.CodeOf(err) {
	case errs.Canceled:
		return !errors.Is(err, context.DeadlineExceeded)
	case errs.PortConflict, errs.InsufficientMemory:
		return true
	}
	return false
}

func (s *Snapshot) BootFailure(ctx context.Context, dir string, i int, err error, logFile string) error {
	if errs.CodeOf(err) == errs.Canceled && errors.Is(context.Cause(ctx), emuboot.ErrStopped) {
		err = errs.WithDetail(err, errs.Reason, "stopped")
	}
	if RetryableBootFailure(err) {
		s.RetryBoot = true
		if saveErr := s.Save(dir); saveErr == nil {
			return RetryError(i, err, logFile)
		}
	}
	return RecoveryError(i, err, logFile)
}

func RetryError(i int, err error, logFile string) *errs.Error {
	hint := fmt.Sprintf("执行桥文件已更新。请再次开机或运行 modavd start %d 核对新版本。若仍无法开机，正常关机后可运行 modavd bridge %d restore。", i, i)
	return withBridgeAdvice(err, bridgeLogAdvice(hint, logFile))
}

// Add the recovery path without hiding the boot failure (e.g. port conflict or WHPX).
func RecoveryError(i int, err error, logFile string) *errs.Error {
	return withBridgeAdvice(err, UpdateAdvice(i, logFile))
}

func withBridgeAdvice(err error, hint string) *errs.Error {
	e := errs.WithDetail(err, errs.BridgeRecovery, "true")
	if errs.DetailsOf(err)[errs.Reason] == "" {
		e.Details[errs.Reason] = RecoveryReason
	}
	return e.WithAdvice(strings.TrimSpace(e.Advice + "\n" + hint))
}
