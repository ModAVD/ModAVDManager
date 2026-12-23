// SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"io"
	"strings"
	"time"
)

// BootStatus is the read-only probe used by List and Info. Keep the normal
// server checks, command fallback and missing-device recovery in Run.
func (c *Client) BootStatus(ctx context.Context, serial string, timeout time.Duration) (booted, answered bool) {
	res := c.Run(ctx, RunOptions{Serial: serial, Timeout: timeout, Reregister: true, tryBootStatus: true},
		"shell", "getprop", "sys.boot_completed")
	return res.Code == 0 && res.Out == "1", res.Code == 0
}

// Leave most of the original timeout for adb.exe on older or busy devices.
// Only accept a complete shell-v2 response including a successful exit frame.
func readBootStatus(parent context.Context, port int, serial string, budget time.Duration) (string, bool) {
	ctx, cancel := context.WithTimeout(parent, min(budget/4, 250*time.Millisecond))
	defer cancel()
	s, err := OpenBinaryShell(ctx, port, serial, "getprop sys.boot_completed")
	if err != nil {
		return "", false
	}
	defer s.Close()
	b, err := io.ReadAll(io.LimitReader(s, 32))
	if err != nil || !s.exited || s.stderr != "" || ctx.Err() != nil {
		return "", false
	}
	value := strings.TrimSpace(string(b))
	return value, value == "" || value == "0" || value == "1"
}
