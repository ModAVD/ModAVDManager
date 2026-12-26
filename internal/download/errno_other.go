//go:build !windows

package download

import "syscall"

var (
	diskFullErrnos    = []syscall.Errno{syscall.ENOSPC}
	unreachableErrnos = []syscall.Errno{syscall.ENETUNREACH, syscall.EHOSTUNREACH}
)
