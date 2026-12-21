//go:build !windows

package posix

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"syscall"
)

// AvailableBytesAt checks the mount referenced by the open descriptor.
func AvailableBytesAt(dir *os.File) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Fstatfs(int(dir.Fd()), &st); err != nil {
		return 0, err
	}
	return availableBytes(dir.Name(), uint64(st.Bavail), uint64(st.Bsize))
}

// AvailableBytes requires an existing path. Use the blocks available to
// this user, which can be fewer than all the unused blocks on the volume.
func AvailableBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return availableBytes(path, uint64(st.Bavail), uint64(st.Bsize))
}

func availableBytes(path string, blocks, size uint64) (uint64, error) {
	if size == 0 || blocks > math.MaxUint64/size {
		return 0, fmt.Errorf("%s 所在磁盘返回了无效的空间信息", path)
	}
	return blocks * size, nil
}

// DiskFreeForPath returns the filesystem bytes available to the caller on the volume
// containing path, using its nearest existing ancestor when path is new.
func DiskFreeForPath(path string) (uint64, error) {
	dir, err := filepath.Abs(path)
	if err != nil {
		return 0, fmt.Errorf("读取磁盘路径 %s: %w", path, err)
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
			return 0, fmt.Errorf("读取磁盘路径 %s: %w", dir, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return 0, fmt.Errorf("找不到 %s 所在的磁盘: %w", path, err)
		}
		dir = parent
	}
	free, err := AvailableBytes(dir)
	if err != nil {
		return 0, fmt.Errorf("读取 %s 所在磁盘的剩余空间: %w", dir, err)
	}
	return free, nil
}
