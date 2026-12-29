package contract

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/host"
)

const (
	// Graceful shutdown budget pieces shared by stop and pre-shutdown recording.
	GracefulDeadline    = 24 * time.Second
	HomeTimeout         = 2 * time.Second
	HomeWait            = 2 * time.Second
	ShutdownSyncTimeout = 2 * time.Second

	// Ordinary log retention defaults shared across logs and diagnostics cleanup.
	LogKeepPerInstance = 10
	LogsDirMaxBytes    = 512 << 20
)

// BootRecord is the content of .mas_<i>.boot (and .mas_<i>.stopped): the qemu
// process (PID + creation time) and guest kernel boot_id of a boot or stop.
type BootRecord struct {
	NextRootOff bool   `json:"next_root_off,omitempty"`
	QemuPID     uint32 `json:"qemu_pid"`
	QemuCreated uint64 `json:"qemu_created"`
	BootID      string `json:"boot_id"`
}

// Names reports whether q is the qemu process this record was written for.
func (r BootRecord) Names(q host.Process) bool {
	return r.QemuPID != 0 && r.QemuCreated != 0 && r.QemuPID == q.PID && r.QemuCreated == q.Created
}

// GuestRebooted reports whether the record names q and the guest now runs
// another kernel boot (bootID; "" = unknown, no reboot).
func (r BootRecord) GuestRebooted(q host.Process, bootID string) bool {
	return r.Names(q) && r.BootID != "" && bootID != "" && bootID != r.BootID
}

// RotateLog moves path to path.1 once it reaches max bytes. A rename that fails
// (another watcher has the file open) is retried at the next start.
func RotateLog(path string, max int64) {
	if st, err := os.Stat(path); err == nil && st.Size() >= max {
		os.Rename(path, path+".1")
	}
}

// BridgeGuestSupported limits the Windows PowerShell bridge and x86-specific
// guest tooling to x86_64 guests: false when config.ini says abi.type or
// hw.cpu.arch is arm64 / arm64-v8a / aarch64.
func BridgeGuestSupported(cfg *avd.Ini) bool {
	for _, key := range []string{"abi.type", "hw.cpu.arch"} {
		switch strings.ToLower(cfg.Value(key)) {
		case "arm64", "arm64-v8a", "aarch64":
			return false
		}
	}
	return true
}

// StopCanceled converts a canceled shutdown context into the standard error.
func StopCanceled(ctx context.Context, i int) error {
	if err := ctx.Err(); err != nil {
		return errs.Wrap(errs.Canceled, err, fmt.Sprintf("已取消（实例 %d 可能仍在关机）", i))
	}
	return nil
}
