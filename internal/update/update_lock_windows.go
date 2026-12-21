//go:build windows

package update

import (
	"context"

	"modavd/internal/host"
	"modavd/internal/win"
)

func takeUpdateLock(ctx context.Context, path string) (*host.FileLock, bool, error) {
	return win.LockContext(ctx, path, windowsUpdateLockWait)
}
