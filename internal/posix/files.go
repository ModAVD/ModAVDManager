//go:build darwin || linux

package posix

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// RootIdentity identifies aliases of one root on both case-sensitive
// and case-insensitive volumes, without conflating distinct case-sensitive roots.
func RootIdentity(path string) string {
	if info, err := os.Stat(path); err == nil {
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
		}
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return filepath.Clean(path)
}

// SamePath uses file identity, honoring both symlinks and the volume's actual
// case rules. A missing or unreadable path cannot establish ownership.
func SamePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	as, err := os.Stat(a)
	if err != nil {
		return false
	}
	bs, err := os.Stat(b)
	return err == nil && os.SameFile(as, bs)
}

// ReadIdentityFile never creates, locks or modifies the emulator's files. Read
// through one handle and reject foreign owners, links, special files, replacement and writes
// during the read, rather than accepting mixed evidence from different files.
func ReadIdentityFile(path string, limit int64) ([]byte, os.FileInfo, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !OwnedFile(before) || before.Size() > limit {
		return nil, nil, errors.New("无效的模拟器归属文件")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, nil, err
	}
	after, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if int64(len(b)) != before.Size() || !OwnedFile(after) || !OwnedFile(current) ||
		!os.SameFile(before, after) || !os.SameFile(before, current) ||
		before.Size() != after.Size() || before.Size() != current.Size() ||
		!before.ModTime().Equal(after.ModTime()) || !before.ModTime().Equal(current.ModTime()) {
		return nil, nil, errors.New("模拟器归属文件在读取时变化")
	}
	return b, before, nil
}
