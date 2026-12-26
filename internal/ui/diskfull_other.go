//go:build !windows

package ui

import (
	"errors"
	"syscall"
)

var diskFullErrors = []syscall.Errno{syscall.ENOSPC}

// diskFull: something could not be written because its drive has no room left.
func diskFull(err error) bool { return errors.Is(err, diskFullErrors[0]) }
