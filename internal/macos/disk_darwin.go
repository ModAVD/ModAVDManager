//go:build darwin && arm64 && cgo

package macos

/*
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
#include <errno.h>
static int daily_openat(int dirfd, const char *name, int flags) {
    return openat(dirfd, name, flags | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
}
static int daily_renameat(int dirfd, const char *src, const char *dst) {
    return renameat(dirfd, src, dirfd, dst) == 0 ? 0 : errno;
}
*/
import "C"

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"modavd/internal/errs"
	"modavd/internal/posix"
)

func dailyOpenAt(dir *os.File, name string, flags int) (*os.File, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return nil, syscall.EINVAL
	}
	path := C.CString(name)
	defer C.free(unsafe.Pointer(path))
	fd, err := C.daily_openat(C.int(dir.Fd()), path, C.int(flags))
	if fd < 0 {
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name)), nil
}

func dailyOpenDirectory(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// AllocatedFileBytes counts host filesystem blocks, excluding sparse-file holes.
// APFS shared extents can remain allocated after replacement; this is a snapshot
// of the file's allocation, not a promise of a volume-wide free-space increase.
func AllocatedFileBytes(path string) (uint64, error) {
	var stat syscall.Stat_t
	if err := syscall.Stat(path, &stat); err != nil {
		return 0, err
	}
	if stat.Blocks < 0 || uint64(stat.Blocks) > math.MaxUint64/512 {
		return 0, errs.New(errs.Internal, "无法确定文件的实际占用空间").WithOutput(fmt.Sprintf("%s: blocks=%d", path, stat.Blocks))
	}
	return uint64(stat.Blocks) * 512, nil
}

func plainSingleFile(info os.FileInfo) bool { return posix.SingleFile(info) }

// CheckCompactFile refuses symlinks and hardlinks before any rewrite occurs.
func CheckCompactFile(path string, expected os.FileInfo) error {
	dir, err := dailyOpenDirectory(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := dailyOpenAt(dir, filepath.Base(path), syscall.O_RDONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !plainSingleFile(info) || !os.SameFile(expected, info) {
		return errs.New(errs.Internal, "数据盘不是独立文件或已被替换，未进行整理").WithAdvice("请先备份实例，再把这个文件换成它的完整副本").WithOutput(path)
	}
	return nil
}

// ReplaceFileDurable flushes the verified copy, then replaces through one held
// directory descriptor. APFS rename is atomic; no remove-then-rename gap exists.
func ReplaceFileDurable(src, dst string) error {
	if filepath.Clean(src) == filepath.Clean(dst) || filepath.Clean(filepath.Dir(src)) != filepath.Clean(filepath.Dir(dst)) {
		return fmt.Errorf("磁盘替换必须在同一目录内")
	}
	dir, err := dailyOpenDirectory(filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := dailyOpenAt(dir, filepath.Base(src), syscall.O_RDWR)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !plainSingleFile(info) {
		return errs.New(errs.Internal, "无法确认整理后的数据盘是独立文件，原数据盘未替换").WithOutput(fmt.Sprintf("%s: %v", src, err))
	}
	old, err := dailyOpenAt(dir, filepath.Base(dst), syscall.O_RDONLY)
	if err != nil {
		return err
	}
	defer old.Close()
	oldInfo, err := old.Stat()
	if err != nil || !plainSingleFile(oldInfo) {
		return errs.New(errs.Internal, "无法确认原数据盘是独立文件，原数据盘未替换").WithOutput(fmt.Sprintf("%s: %v", dst, err))
	}
	if err := posix.SyncFile(f); err != nil {
		return errs.Wrap(errs.Internal, err, "未能将整理后的数据盘写入磁盘，原数据盘未替换").WithOutput(err.Error())
	}
	a, b := C.CString(filepath.Base(src)), C.CString(filepath.Base(dst))
	defer C.free(unsafe.Pointer(a))
	defer C.free(unsafe.Pointer(b))
	if code := C.daily_renameat(C.int(dir.Fd()), a, b); code != 0 {
		return syscall.Errno(code)
	}
	if err := dir.Sync(); err != nil {
		return errs.Wrap(errs.Internal, err, "数据盘已替换，但无法确认此次替换已保存到磁盘").WithOutput(err.Error())
	}
	return nil
}

// RunBound owns a new process group so cancellation also stops tool children.
func RunBound(ctx context.Context, exe string, args ...string) ([]byte, []byte, *os.ProcessState, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	posix.BindCommand(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), cmd.ProcessState, err
}
