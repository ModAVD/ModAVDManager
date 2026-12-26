//go:build (darwin && cgo) || (linux && amd64)

package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"modavd/internal/errs"
)

const lockPollInterval = 100 * time.Millisecond

// FileLock holds an exclusive flock until Unlock or process exit.
type FileLock struct{ f *os.File }

// A probe and a contender must use the same regular file. Never wait on a
// FIFO in place of it, even for a read-only status query.
func openLockFile(path string, flags int) (*os.File, error) {
	f, err := os.OpenFile(path, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o644)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && st.Mode().IsRegular() {
		return f, nil
	}
	f.Close()
	if err == nil {
		err = fmt.Errorf("锁文件不是普通文件")
	}
	return nil, err
}

// TryLock takes the lock now or returns ok=false when someone else holds it.
func TryLock(path string) (*FileLock, bool, error) { return Lock(path, 0) }

// Lock creates the lock file and its directory, then waits up to timeout for an
// exclusive flock. A busy lock is not an error; other failures are reported.
func Lock(path string, timeout time.Duration) (*FileLock, bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, false, errs.Wrap(errs.Internal, err, "无法创建用于保护文件的目录").WithOutput(fmt.Sprintf("建不了锁文件目录 %s: %v", filepath.Dir(path), err))
	}
	f, err := openLockFile(path, os.O_RDWR|os.O_CREATE)
	if err != nil {
		return nil, false, errs.Wrap(errs.Internal, err, "无法打开文件的占用记录").WithOutput(fmt.Sprintf("打不开锁文件 %s: %v", path, err))
	}
	deadline := time.Now().Add(timeout)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &FileLock{f: f}, true, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			f.Close()
			return nil, false, errs.Wrap(errs.Internal, err, "无法锁定文件以防止同时修改").WithOutput(fmt.Sprintf("锁文件 %s 加锁失败: %v", path, err))
		}
		left := time.Until(deadline)
		if left <= 0 {
			f.Close()
			return nil, false, nil
		}
		time.Sleep(min(lockPollInterval, left))
	}
}

// Unlock releases and closes; nil-safe. Keep the file so later contenders lock
// the same inode instead of creating a second lock under an existing holder.
func (l *FileLock) Unlock() {
	if l == nil || l.f == nil {
		return
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	_ = l.f.Close() // closing also releases the lock when explicit unlocking fails
	l.f = nil
}

// ExclusiveLockHeld is a read-only shared-lock probe. Missing files are free;
// never create a file or directory just to inspect lifecycle state.
func ExclusiveLockHeld(path string) (bool, error) {
	f, err := openLockFile(path, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	fd := int(f.Fd())
	err = syscall.Flock(fd, syscall.LOCK_SH|syscall.LOCK_NB)
	if err == nil {
		return false, syscall.Flock(fd, syscall.LOCK_UN)
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return true, nil
	}
	return false, err
}
