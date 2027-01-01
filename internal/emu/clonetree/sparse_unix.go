//go:build linux || darwin

package clonetree

import (
	"context"
	"errors"
	"io"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func KeepsHoles() bool { return true }

func occupied(path string) (uint64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return uint64(fi.Sys().(*syscall.Stat_t).Blocks) * 512, nil
}

// A Next raw disk can be hundreds of GiB in length. Copy data ranges only.
// Filesystems may report the entire file as data; return to the regular
// path for its additional free-space check before creating anything.
func CopySparse(ctx context.Context, from, to string, logical int64, buf []byte, added func(int64)) (handled bool, err error) {
	if logical == 0 {
		return false, nil
	}
	n, err := occupied(from)
	if err != nil || n >= uint64(logical) {
		return false, err
	}
	in, err := os.Open(from)
	if err != nil {
		return true, err
	}
	defer in.Close()
	stat, err := in.Stat()
	if err != nil {
		return true, err
	}
	if stat.Size() != logical {
		return true, errors.New("sparse source changed size")
	}
	if len(buf) == 0 {
		return true, io.ErrShortBuffer
	}
	type extent struct{ begin, end int64 }
	var ranges []extent
	var total int64
	for pos := int64(0); pos < logical; {
		if err = ctx.Err(); err != nil {
			return true, err
		}
		off, e := unix.Seek(int(in.Fd()), pos, unix.SEEK_DATA)
		if errors.Is(e, unix.ENXIO) {
			break
		}
		if errors.Is(e, unix.EINVAL) || errors.Is(e, unix.ENOTSUP) {
			return false, nil
		}
		if e != nil {
			return true, e
		}
		stop, e := unix.Seek(int(in.Fd()), off, unix.SEEK_HOLE)
		if e != nil {
			return true, e
		}
		if off < pos || stop <= off || stop > logical {
			return true, io.ErrUnexpectedEOF
		}
		total += stop - off
		if uint64(total) > n {
			return false, nil
		}
		ranges = append(ranges, extent{off, stop})
		pos = stop
	}
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return true, err
	}
	defer func() {
		dst.Close()
		if err != nil {
			_ = os.Remove(to)
		}
	}()
	for _, r := range ranges {
		for off := r.begin; off < r.end; {
			if err = ctx.Err(); err != nil {
				return true, err
			}
			chunk := buf[:min(int64(len(buf)), r.end-off)]
			if _, err = in.ReadAt(chunk, off); err != nil {
				return true, err
			}
			if _, err = dst.WriteAt(chunk, off); err != nil {
				return true, err
			}
			added(int64(len(chunk)))
			off += int64(len(chunk))
		}
	}
	if err = ctx.Err(); err != nil {
		return true, err
	}
	current, err := in.Stat()
	if err != nil {
		return true, err
	}
	if current.Size() != logical || !current.ModTime().Equal(stat.ModTime()) {
		return true, errors.New("sparse source changed during copy")
	}
	if err = dst.Truncate(logical); err != nil {
		return true, err
	}
	if err = dst.Sync(); err != nil {
		return true, err
	}
	return true, dst.Close()
}

// cloneExtents is optional. File identity must stay private even when the
// host can also share the physical extents of seeds and writable layers.
func cloneExtents(from, to string, size int64) (handled bool, err error) {
	st, err := os.Lstat(from)
	if err != nil {
		return false, err
	}
	if !st.Mode().IsRegular() {
		return false, nil
	}
	if err = reflink(from, to); err != nil {
		if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EXDEV) ||
			errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.ENOSYS) {
			return false, nil
		}
		return true, err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(to)
		}
	}()
	destInfo, err := os.Lstat(to)
	if err != nil {
		return true, err
	}
	if !destInfo.Mode().IsRegular() || destInfo.Size() != size || os.SameFile(st, destInfo) {
		return true, errors.New("invalid copy-on-write image")
	}
	if destInfo.Mode().Perm() != 0600 {
		if err = os.Chmod(to, 0600); err != nil {
			return true, err
		}
	}
	f, err := os.OpenFile(to, os.O_RDWR, 0)
	if err != nil {
		return true, err
	}
	err = f.Sync()
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return true, err
}
