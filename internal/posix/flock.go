//go:build darwin || linux

package posix

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// SingleFile rejects symlinks, special files and extra hard links.
func SingleFile(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && st.Nlink == 1
}

// OwnedFile checks the effective owner and rejects special mode bits.
// Callers enforce the read, write and execute permissions for their use.
func OwnedFile(info os.FileInfo) bool {
	return SingleFile(info) && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()) &&
		info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0
}

// LockFile takes LOCK_SH or LOCK_EX on an already opened file. Callers
// choose permissions and creation policy and always close f. A successful
// lock must still refer to the same directory entry after any wait.
func LockFile(ctx context.Context, f *os.File, how int, wait bool) (result error) {
	if how != syscall.LOCK_SH && how != syscall.LOCK_EX {
		return syscall.EINVAL
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err == nil {
			defer func() {
				if result != nil {
					_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				}
			}()
			info, err := f.Stat()
			if err != nil {
				return err
			}
			current, err := os.Lstat(f.Name())
			if err != nil {
				return err
			}
			if !SingleFile(info) || !os.SameFile(info, current) {
				return syscall.ESTALE
			}
			return ctx.Err()
		}
		if !wait || !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}
