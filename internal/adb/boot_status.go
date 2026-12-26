// SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"io"
	"strings"
	"time"
)

// BootStatus reads sys.boot_completed for status queries and boot waits.
// A fresh launch handles registration itself. An adopted boot and status
// queries retain Run's missing-device recovery.
func (c *Client) BootStatus(ctx context.Context, serial string, timeout time.Duration, reregister bool) (booted, answered bool) {
	res := c.Run(ctx, RunOptions{Serial: serial, Timeout: timeout, Reregister: reregister, tryBootStatus: true},
		"shell", "getprop", "sys.boot_completed")
	return res.Code == 0 && res.Out == "1", res.Code == 0
}

// Leave most of the original timeout for adb.exe on older or busy devices.
// The bool says whether the result is conclusive, not whether Android booted.
func readBootStatus(parent context.Context, port int, serial string, budget time.Duration, reregister bool) (Result, bool) {
	ctx, cancel := context.WithTimeout(parent, min(budget/4, 250*time.Millisecond))
	defer cancel()
	s, err := OpenBinaryShell(ctx, port, serial, "getprop sys.boot_completed")
	if err != nil {
		// A fresh launcher already owns registration. Don't spawn adb.exe
		// to ask the same server again about a missing/offline transport.
		// This is still an unanswered probe, including for recovery logic.
		if fail, ok := err.(*transportFailure); ok && !reregister && ctx.Err() == nil &&
			(fail.reason == "device '"+serial+"' not found" || fail.reason == "device offline") {
			return Result{Code: 1, Out: fail.Error()}, true
		}
		return Result{}, false
	}
	defer s.Close()
	b, err := io.ReadAll(io.LimitReader(s, 32))
	if err != nil || !s.exited || s.stderr != "" || ctx.Err() != nil {
		return Result{}, false
	}
	value := strings.TrimSpace(string(b))
	return Result{Out: value}, value == "" || value == "0" || value == "1"
}
