// SPDX-License-Identifier: AGPL-3.0-or-later
//go:build !windows

package adb

import (
	"context"
	"time"
)

// Only adb.exe has the startup diagnostic checked by the Windows client.
func (*Client) canRetryDaemon(context.Context, RunOptions, []string, Result, int, time.Time) bool {
	return false
}
