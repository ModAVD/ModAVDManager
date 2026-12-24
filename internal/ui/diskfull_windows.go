package ui

import (
	"errors"
	"syscall"
)

// ERROR_HANDLE_DISK_FULL and ERROR_DISK_FULL
var diskFullErrors = []syscall.Errno{39, 112}

// diskFull: something could not be written because its drive has no room left.
func diskFull(err error) bool {
	for _, e := range diskFullErrors {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
