package download

import "syscall"

var (
	// ERROR_DISK_FULL, ERROR_HANDLE_DISK_FULL
	diskFullErrnos = []syscall.Errno{syscall.ENOSPC, 112, 39}
	// WSAENETUNREACH, WSAEHOSTUNREACH
	unreachableErrnos = []syscall.Errno{syscall.ENETUNREACH, syscall.EHOSTUNREACH, 10051, 10065}
)
