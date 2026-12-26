//go:build windows

package clonetree

import (
	"context"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/windows"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/win"
)

// KeepsHoles: this platform's CopySparse writes only the allocated ranges, so a copy keeps the source's
// holes and the clone plan may count what the source occupies.
func KeepsHoles() bool { return true }

// CopySparse copies a sparse file by writing only its allocated ranges into a target marked sparse, so the copy
// occupies what the source does instead of its logical length. handled=false (and no error) when the file is not
// sparse or the volume cannot do it: the caller then does the ordinary copy. A plain file never takes this path, so
// the classic instance's disks are copied exactly as before.
func CopySparse(ctx context.Context, from, to string, logical int64, buf []byte, added func(int64)) (handled bool, err error) {
	in, err := os.Open(from)
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, fmt.Sprintf("读不了 %s：%v", from, err))
	}
	defer in.Close()
	ranges, err := win.FileAllocatedRanges(in, logical)
	if err != nil {
		if err == windows.ERROR_INVALID_FUNCTION || err == windows.ERROR_NOT_SUPPORTED {
			return false, nil
		}
		return false, errs.Wrap(errs.Internal, err, fmt.Sprintf("读不了 %s 已分配的区段：%v", from, err))
	}
	var allocated int64
	for _, r := range ranges {
		allocated += r.Length
	}
	if allocated >= logical {
		return false, nil // not sparse: the ordinary copy
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, fmt.Sprintf("写不了 %s：%v", to, err))
	}
	fail := func(err error) (bool, error) {
		out.Close()
		os.Remove(to)
		return true, err
	}
	var returned uint32
	if err := windows.DeviceIoControl(windows.Handle(out.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &returned, nil); err != nil {
		if err == windows.ERROR_INVALID_FUNCTION || err == windows.ERROR_NOT_SUPPORTED {
			out.Close()
			os.Remove(to)
			return false, nil
		}
		return fail(errs.Wrap(errs.Internal, err, fmt.Sprintf("设不了 %s 的稀疏属性：%v", to, err)))
	}
	for _, r := range ranges {
		if err := contract.CtxErr(ctx); err != nil {
			return fail(err)
		}
		if _, err := in.Seek(r.Offset, io.SeekStart); err != nil {
			return fail(errs.Wrap(errs.Internal, err, fmt.Sprintf("定位 %s 失败：%v", from, err)))
		}
		if _, err := out.Seek(r.Offset, io.SeekStart); err != nil {
			return fail(errs.Wrap(errs.Internal, err, fmt.Sprintf("定位 %s 失败：%v", to, err)))
		}
		for left := r.Length; left > 0; {
			// Every block, not only every range: a long range must stop soon after a cancel.
			if err := contract.CtxErr(ctx); err != nil {
				return fail(err)
			}
			n := int64(len(buf))
			if n > left {
				n = left
			}
			read, rerr := io.ReadFull(in, buf[:n])
			if read > 0 {
				if _, werr := out.Write(buf[:read]); werr != nil {
					return fail(errs.Wrap(errs.Internal, werr, fmt.Sprintf("写 %s 失败：%v", to, werr)))
				}
				added(int64(read))
				left -= int64(read)
			}
			if rerr != nil {
				return fail(errs.Wrap(errs.Internal, rerr, fmt.Sprintf("读 %s 失败：%v", from, rerr)))
			}
		}
	}
	if err := out.Truncate(logical); err != nil {
		return fail(errs.Wrap(errs.Internal, err, fmt.Sprintf("设 %s 的长度失败：%v", to, err)))
	}
	if err := out.Sync(); err != nil {
		return fail(errs.Wrap(errs.Internal, err, fmt.Sprintf("刷新 %s 失败：%v", to, err)))
	}
	if err := out.Close(); err != nil {
		return true, errs.Wrap(errs.Internal, err, fmt.Sprintf("写 %s 失败：%v", to, err))
	}
	return true, nil
}
