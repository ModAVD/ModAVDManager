//go:build darwin && arm64 && cgo

package baseline

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	diskName   = "userdata-qemu.img"
	blockBytes = 1 << 20
)

type Method string

const (
	Clone Method = "apfs_clone"
	Copy  Method = "copy"
)

// Work from open descriptors. Device and filesystem checks on the workspace
// root alone miss a volume mounted under the instance's AVD directory.
type diskOps struct {
	volumes func(*os.File, *os.File) (bool, error)
	clone   func(int, int, string, int) error
	free    func(*os.File) (uint64, error)
	copy    func(context.Context, *os.File, *os.File, int64) error
}

func nativeDiskOps() diskOps {
	return diskOps{sameAPFS, unix.Fclonefileat, diskFree, copyRaw}
}

func sameAPFS(src, dir *os.File) (bool, error) {
	var a, b unix.Statfs_t
	if err := unix.Fstatfs(int(src.Fd()), &a); err != nil {
		return false, err
	}
	if err := unix.Fstatfs(int(dir.Fd()), &b); err != nil {
		return false, err
	}
	return a.Fsid == b.Fsid && unix.ByteSliceToString(a.Fstypename[:]) == "apfs" && unix.ByteSliceToString(b.Fstypename[:]) == "apfs", nil
}

func diskFree(dir *os.File) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &st); err != nil {
		return 0, err
	}
	if st.Bsize == 0 || st.Bavail > ^uint64(0)/uint64(st.Bsize) {
		return 0, syscall.EOVERFLOW
	}
	return st.Bavail * uint64(st.Bsize), nil
}

func singleFile(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && stat.Nlink == 1 && stat.Uid == uint32(os.Geteuid()) &&
		info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0
}

// A data disk may be hundreds of GiB with only a few GiB allocated. Process
// aligned logical blocks, skipping holes and all-zero blocks. The digest is
// independent of the physical extent map and of sparse-copy support.
func blocks(ctx context.Context, f *os.File, size int64, visit func(int64, []byte) error) error {
	buf := make([]byte, blockBytes)
	zero := make([]byte, blockBytes)
	sparse := true
	for pos := int64(0); pos < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		if sparse {
			data, err := unix.Seek(int(f.Fd()), pos, unix.SEEK_DATA)
			switch {
			case errors.Is(err, syscall.ENXIO):
				return nil
			case errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EINVAL):
				sparse = false
			case err != nil:
				return err
			case data < pos || data > size:
				return syscall.EIO
			case data == size:
				return nil
			default:
				pos = data / blockBytes * blockBytes
			}
		}
		part := buf[:min(int64(len(buf)), size-pos)]
		if _, err := f.ReadAt(part, pos); err != nil {
			return err
		}
		if !bytes.Equal(part, zero[:len(part)]) {
			if err := visit(pos, part); err != nil {
				return err
			}
		}
		pos += int64(len(part))
	}
	return ctx.Err()
}

func fingerprint(ctx context.Context, f *os.File, size int64) (string, error) {
	h := sha256.New()
	h.Write([]byte("modavd-raw-image-v1\n"))
	h.Write(binary.BigEndian.AppendUint64(nil, uint64(size)))
	err := blocks(ctx, f, size, func(pos int64, data []byte) error {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(pos)))
		h.Write(data)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

func copyRaw(ctx context.Context, src, dst *os.File, size int64) error {
	if err := dst.Truncate(size); err != nil {
		return err
	}
	return blocks(ctx, src, size, func(pos int64, data []byte) error {
		n, err := dst.WriteAt(data, pos)
		if err == nil && n != len(data) {
			return io.ErrShortWrite
		}
		return err
	})
}

func openDir(path string) (*os.File, error) {
	dir, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	info, err := dir.Stat()
	if err == nil && (info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0022 != 0) {
		err = syscall.EPERM
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

// Produce an independent, writable raw disk and publish only after a full
// digest check. The containing instance directory is still unpublished.
func (d diskOps) derive(ctx context.Context, src *os.File, seal receipt, target string, reserve uint64) (Method, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	si, err := src.Stat()
	if err != nil {
		return "", err
	}
	if !singleFile(si) || si.Mode().Perm() != 0400 || si.Size() != seal.Bytes {
		return "", ErrChanged
	}
	dir, err := openDir(target)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	canClone, err := d.volumes(src, dir)
	if err != nil {
		return "", err
	}
	dfd := int(dir.Fd())
	tmp := ".derive-" + rand.Text()
	method := Copy
	if canClone {
		err = d.clone(int(src.Fd()), dfd, tmp, 0)
		switch {
		case err == nil:
			method = Clone
		case errors.Is(err, syscall.EXDEV), errors.Is(err, syscall.ENOTSUP):
			// Both indicate that the destination cannot clone this file.
		default:
			return "", fmt.Errorf("clone disk: %w", err)
		}
	}
	flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	if method == Copy {
		free, err := d.free(dir)
		if err != nil {
			return "", err
		}
		if free < reserve || free-reserve < uint64(seal.Bytes) {
			return "", syscall.ENOSPC
		}
		flags = unix.O_RDWR | unix.O_CREAT | unix.O_EXCL | unix.O_CLOEXEC | unix.O_NOFOLLOW
	}
	fd, err := unix.Openat(dfd, tmp, flags, 0600)
	if err != nil {
		if method == Clone {
			_ = unix.Unlinkat(dfd, tmp, 0)
		}
		return "", err
	}
	defer unix.Unlinkat(dfd, tmp, 0)
	dst := os.NewFile(uintptr(fd), filepath.Join(target, tmp))
	defer dst.Close()
	info, err := dst.Stat()
	if err != nil {
		return "", err
	}
	if !singleFile(info) || os.SameFile(info, si) {
		return "", ErrChanged
	}
	if method == Copy {
		if err = d.copy(ctx, src, dst, seal.Bytes); err != nil {
			return "", fmt.Errorf("copy disk: %w", err)
		}
	}
	if err = dst.Chmod(0600); err != nil {
		return "", err
	}
	if err = dst.Sync(); err != nil {
		return "", err
	}
	if info, err = dst.Stat(); err != nil {
		return "", err
	}
	if info.Size() != seal.Bytes {
		return "", ErrChanged
	}
	sum, err := fingerprint(ctx, dst, seal.Bytes)
	if err != nil {
		return "", err
	}
	if sum != seal.Digest {
		return "", ErrChanged
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = unix.RenameatxNp(dfd, tmp, dfd, diskName, unix.RENAME_EXCL); err != nil {
		return "", err
	}
	if err = dir.Sync(); err != nil {
		// This directory belongs exclusively to the unfinished creation.
		_ = unix.Unlinkat(dfd, diskName, 0)
		return "", err
	}
	return method, nil
}
