//go:build darwin || linux

package posix

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"modavd/internal/errs"
)

// AvailableBytes requires an existing path. Use the blocks available to
// this user, which can be fewer than all the unused blocks on the volume.
func AvailableBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return availableBytes(uint64(st.Bavail), int64(st.Bsize))
}

// DiskFreeForPath returns the filesystem bytes available to the caller on the volume
// containing path, using its nearest existing ancestor when path is new.
func DiskFreeForPath(path string) (uint64, error) {
	dir, err := filepath.Abs(path)
	if err != nil {
		return 0, errs.Wrap(errs.Internal, err, "无法确定安装位置所在的磁盘").WithOutput(fmt.Sprintf("%s: %v", path, err))
	}
	for {
		info, err := os.Stat(dir)
		if err == nil {
			if !info.IsDir() {
				dir = filepath.Dir(dir)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return 0, errs.Wrap(errs.Internal, err, "找不到所选位置的磁盘").WithOutput(fmt.Sprintf("%s: %v", path, err))
		}
		dir = parent
	}
	free, err := AvailableBytes(dir)
	if err != nil {
		return 0, errs.Wrap(errs.Internal, err, "无法查看安装位置所在磁盘的可用空间").WithOutput(fmt.Sprintf("%s: %v", dir, err))
	}
	return free, nil
}
