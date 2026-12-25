//go:build !windows

package components

import (
	"context"
	"time"

	"modavd/internal/host"
)

// Only Windows uses the plaintext image generation lock.
func waitPlaintextCacheLock(context.Context, string, time.Duration) (*host.FileLock, error) {
	return nil, nil
}
