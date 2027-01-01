//go:build !windows

package sharedisk

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const syncBeforeRangeQuery = false

type rawRange struct{ Offset, Length int64 }

func rawRanges(ctx context.Context, f *os.File, size int64) ([]rawRange, error) {
	var ranges []rawRange
	for pos := int64(0); pos < size; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start, err := unix.Seek(int(f.Fd()), pos, unix.SEEK_DATA)
		if err == unix.ENXIO {
			break
		}
		if err == unix.EINVAL || err == unix.ENOTSUP {
			return []rawRange{{0, size}}, nil
		}
		if err != nil {
			return nil, err
		}
		end, err := unix.Seek(int(f.Fd()), start, unix.SEEK_HOLE)
		if err != nil {
			return nil, err
		}
		if start < pos || end <= start || end > size {
			return nil, io.ErrUnexpectedEOF
		}
		ranges = append(ranges, rawRange{start, end - start})
		pos = end
	}
	return ranges, nil
}

func (v Volume) rawBacking(_ context.Context, _ object, target string, _ int64) (string, func() error, error) {
	return target, nil, nil
}

func singleFile(_ string, fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Nlink == 1
}

func fileNumber(_ string, fi os.FileInfo) uint64 {
	return uint64(fi.Sys().(*syscall.Stat_t).Ino)
}

func allocated(path string) (int64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return st.Sys().(*syscall.Stat_t).Blocks * 512, nil
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Index files are already flushed. Their destination can be new and is in a sibling directory.
func publishIndex(from, to string) error { return publish(from, to) }

func publish(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	return syncDir(filepath.Dir(to))
}
