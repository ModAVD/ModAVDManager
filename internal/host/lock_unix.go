//go:build (darwin && cgo) || (linux && amd64)

package host

import (
	"time"

	"modavd/internal/posix"
)

type FileLock = posix.FileLock

func Lock(path string, timeout time.Duration) (*FileLock, bool, error) {
	return posix.Lock(path, timeout)
}

func TryLock(path string) (*FileLock, bool, error) { return posix.TryLock(path) }

func ExclusiveLockHeld(path string) (bool, error) { return posix.ExclusiveLockHeld(path) }
