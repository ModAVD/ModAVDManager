//go:build windows

package win

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"modavd/internal/errs"
)

// ExclusiveLockHeld probes with a shared byte-range lock. Concurrent probes do
// not conflict with each other; only a real exclusive owner reports held=true.
// Closing the handle releases the probe even on error. An absent file has no owner; a probe must not create it.
func ExclusiveLockHeld(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	var ol syscall.Overlapped
	r, err := call(procLockFileEx, f.Fd(), lockfileFailImmediately, 0, 0xFFFFFFFF, 0xFFFFFFFF,
		uintptr(unsafe.Pointer(&ol)))
	if r != 0 {
		return false, nil
	}
	if err == errorLockViolation {
		return true, nil
	}
	return false, errs.Wrap(errs.Internal, err, "无法确认文件是否正被其他程序使用").WithOutput(fmt.Sprintf("锁文件 %s 查询失败: %v", path, err))
}
