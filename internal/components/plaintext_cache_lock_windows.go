//go:build windows

package components

import (
	"context"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/win"
)

func waitPlaintextCacheLock(ctx context.Context, path string, timeout time.Duration) (*host.FileLock, error) {
	lock, ok, err := win.LockContext(ctx, path, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.New(errs.Busy, "等待明文 system.img 缓存锁超时")
	}
	return lock, nil
}
