//go:build linux && amd64

package host

import (
	"context"
	"time"

	"golang.org/x/sys/unix"
)

func DiskFree(path string) (uint64, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return 0, err
	}
	return fs.Bavail * uint64(fs.Bsize), nil
}

func MetalDevices(context.Context) ([]string, error) { return nil, errUnsupported }

// Every process sees the same boot clock, including after suspend.
func MonotonicMS() int64 {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts) != nil {
		return time.Now().UnixMilli()
	}
	return ts.Nano() / int64(time.Millisecond)
}
