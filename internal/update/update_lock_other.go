//go:build !windows

package update

import (
	"context"

	"modavd/internal/host"
)

func takeUpdateLock(ctx context.Context, path string) (*host.FileLock, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return host.TryLock(path)
}
