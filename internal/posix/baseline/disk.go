//go:build darwin || linux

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
	"modavd/internal/posix"
)

const (
	diskName   = "userdata-qemu.img"
	blockBytes = 1 << 20
)

type Method string

const Copy Method = "copy"

// Work from open descriptors. Device and filesystem checks on the workspace
// root alone miss a volume mounted under the instance's AVD directory.
type diskOps struct {
	volumes     func(*os.File, *os.File) (bool, error)
	clone       func(int, int, string) error
	cloneMethod Method
	free        func(*os.File) (uint64, error)
	copy        func(context.Context, *os.File, *os.File, int64) error
}

func (d diskOps) canClone(src, dir *os.File) (bool, error) {
	if d.volumes == nil || d.clone == nil {
		return false, nil
	}
	return d.volumes(src, dir)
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
			case errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EOPNOTSUPP), errors.Is(err, syscall.EINVAL):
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
	// Hash in the original logical blocks, but write only runs of
	// nonzero ext4 pages. A single byte must not allocate a whole MiB.
	const page = 4096
	var zero [page]byte
	return blocks(ctx, src, size, func(pos int64, data []byte) error {
		start := -1
		for i := 0; i < len(data); i += page {
			end := min(i+page, len(data))
			if !bytes.Equal(data[i:end], zero[:end-i]) {
				if start < 0 {
					start = i
				}
				if end < len(data) {
					continue
				}
			} else {
				end = i
			}
			if start >= 0 {
				n, err := dst.WriteAt(data[start:end], pos+int64(start))
				if err != nil {
					return err
				}
				if n != end-start {
					return io.ErrShortWrite
				}
				start = -1
			}
		}
		return nil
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
	if !posix.OwnedFile(si) || si.Mode().Perm() != 0400 || si.Size() != seal.Bytes {
		return "", ErrChanged
	}
	dir, err := openDir(target)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	dfd := int(dir.Fd())
	var existing unix.Stat_t
	if err = unix.Fstatat(dfd, diskName, &existing, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		return "", os.ErrExist
	} else if !errors.Is(err, syscall.ENOENT) {
		return "", err
	}
	canClone, err := d.canClone(src, dir)
	if err != nil {
		return "", err
	}
	tmp := ".derive-" + rand.Text()
	method := Copy
	if canClone {
		err = d.clone(int(src.Fd()), dfd, tmp)
		switch {
		case err == nil:
			method = d.cloneMethod
		case errors.Is(err, syscall.EXDEV), errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EOPNOTSUPP):
			// Clone is unsupported for this file or volume.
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
		// Sparse allocation, not the logical partition size, estimates
		// the initial copy. Recheck the actual reserve before publishing.
		blocks := si.Sys().(*syscall.Stat_t).Blocks
		if blocks < 0 || uint64(blocks) > ^uint64(0)/512 {
			return "", syscall.EOVERFLOW
		}
		need := min(uint64(seal.Bytes), uint64(blocks)*512)
		if free < reserve || free-reserve < need {
			return "", syscall.ENOSPC
		}
		flags = unix.O_RDWR | unix.O_CREAT | unix.O_EXCL | unix.O_CLOEXEC | unix.O_NOFOLLOW
	}
	fd, err := unix.Openat(dfd, tmp, flags, 0600)
	if err != nil {
		if method != Copy {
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
	if !posix.OwnedFile(info) || os.SameFile(info, si) {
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
	if err = posix.SyncFile(dst); err != nil {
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
	if method == Copy && reserve > 0 {
		free, err := d.free(dir)
		if err != nil {
			return "", err
		}
		if free < reserve {
			return "", syscall.ENOSPC
		}
	}
	if err = renameNoReplaceAt(dfd, tmp, diskName); err != nil {
		return "", err
	}
	if err = dir.Sync(); err != nil {
		// This directory belongs exclusively to the unfinished creation.
		_ = unix.Unlinkat(dfd, diskName, 0)
		return "", err
	}
	return method, nil
}
