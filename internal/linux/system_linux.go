//go:build linux && amd64

package linux

import (
	"time"

	"golang.org/x/sys/unix"
)

// Every process sees the same boot clock, including after suspend.
func MonotonicMS() int64 {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts) != nil {
		return time.Now().UnixMilli()
	}
	return ts.Nano() / int64(time.Millisecond)
}
