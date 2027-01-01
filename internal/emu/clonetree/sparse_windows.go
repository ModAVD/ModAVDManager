//go:build windows

package clonetree

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"syscall"

	"golang.org/x/sys/windows"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/win"
)

// KeepsHoles: this platform's CopySparse writes only the allocated ranges, so a copy keeps the source's
// holes and the clone plan may count what the source occupies.
func KeepsHoles() bool { return true }

// CopySparse uses the native extent map for marked files. On a volume
// with implicit holes it reads the file and skips zero pages. A false
// result lets the caller check space again before making a dense copy.
func CopySparse(ctx context.Context, from, to string, logical int64, buf []byte, added func(int64)) (handled bool, err error) {
	st, err := os.Stat(from)
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法读取原文件").WithOutput(fmt.Sprintf("%s: %v", from, err))
	}
	implicit := st.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_SPARSE_FILE == 0
	var allocated int64
	if implicit {
		if logical < 4096 {
			return false, nil
		}
		var ok bool
		allocated, ok = win.ImplicitSparseSize(from)
		if !ok {
			return false, nil
		}
	}
	if len(buf) == 0 {
		return false, io.ErrShortBuffer
	}
	in, err := os.OpenFile(from, os.O_RDWR, 0)
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法以读写方式打开原文件，已停止复制").WithOutput(fmt.Sprintf("%s: %v", from, err))
	}
	defer in.Close()
	// Right after shutdown NTFS can omit dirty ranges even though their data is already readable.
	if err := in.Sync(); err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法确认原文件已写入磁盘，已停止复制").WithOutput(fmt.Sprintf("%s: %v", from, err))
	}
	before, err := in.Stat()
	if err != nil || before.Size() != logical || !os.SameFile(st, before) {
		return false, errs.New(errs.PrecheckFailed, "实例配置已变更，请重新复制").WithOutput(from)
	}
	var ranges []win.FileRange
	if !implicit {
		ranges, err = win.FileAllocatedRanges(in, logical)
		if err != nil {
			if err == windows.ERROR_INVALID_FUNCTION || err == windows.ERROR_NOT_SUPPORTED {
				return false, nil
			}
			return false, errs.Wrap(errs.Internal, err, "无法确定原文件中需要复制的部分").WithOutput(fmt.Sprintf("%s: %v", from, err))
		}
		for i, r := range ranges {
			// A cluster-aligned allocation can extend beyond the last
			// logical byte. Do not read past EOF on a partial final page.
			if r.Offset < 0 || r.Offset >= logical {
				return false, errs.New(errs.PrecheckFailed, "无法确定原文件中需要复制的部分").WithOutput(from)
			}
			r.Length = min(r.Length, logical-r.Offset)
			ranges[i] = r
			allocated += r.Length
		}
		if allocated >= logical {
			return false, nil
		}
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法创建副本文件").WithOutput(fmt.Sprintf("%s: %v", to, err))
	}
	fail := func(err error) (bool, error) {
		out.Close()
		os.Remove(to)
		return true, err
	}
	fallback := func() (bool, error) {
		closeErr := out.Close()
		if err := os.Remove(to); err != nil {
			return true, err
		}
		return false, closeErr
	}
	if implicit {
		// Check the destination independently before extending it to the
		// real length. On a different volume the same seek may allocate
		// every byte. Let the caller recheck space for a dense copy then.
		if err := out.Truncate(min(logical, 64<<10)); err != nil {
			return fail(err)
		}
		if n, ok := win.ImplicitSparseSize(to); !ok || n != 0 {
			return fallback()
		}
		if err := copyNonzeroPages(ctx, in, out, logical, allocated, buf, added); err != nil {
			return fail(err)
		}
	} else {
		var returned uint32
		if err := windows.DeviceIoControl(windows.Handle(out.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &returned, nil); err != nil {
			if err == windows.ERROR_INVALID_FUNCTION || err == windows.ERROR_NOT_SUPPORTED {
				return fallback()
			}
			return fail(errs.Wrap(errs.Internal, err, "无法为副本文件启用节省磁盘空间的存储方式").WithOutput(fmt.Sprintf("%s: %v", to, err)))
		}
	}
	for _, r := range ranges {
		if err := contract.CtxErr(ctx); err != nil {
			return fail(err)
		}
		if _, err := in.Seek(r.Offset, io.SeekStart); err != nil {
			return fail(errs.Wrap(errs.Internal, err, "无法定位要复制的原文件内容").WithOutput(fmt.Sprintf("%s: %v", from, err)))
		}
		if _, err := out.Seek(r.Offset, io.SeekStart); err != nil {
			return fail(errs.Wrap(errs.Internal, err, "无法定位要写入的副本位置").WithOutput(fmt.Sprintf("%s: %v", to, err)))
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
					return fail(errs.Wrap(errs.Internal, werr, "未能完整写入副本文件").WithOutput(fmt.Sprintf("%s: %v", to, werr)))
				}
				added(int64(read))
				left -= int64(read)
			}
			if rerr != nil {
				return fail(errs.Wrap(errs.Internal, rerr, "未能完整读取原文件").WithOutput(fmt.Sprintf("%s: %v", from, rerr)))
			}
		}
	}
	if err := contract.CtxErr(ctx); err != nil {
		return fail(err)
	}
	if after, err := in.Stat(); err != nil || after.Size() != logical || !after.ModTime().Equal(before.ModTime()) {
		return fail(errs.New(errs.PrecheckFailed, "实例配置已变更，请重新复制").WithOutput(from))
	}
	if err := out.Truncate(logical); err != nil {
		return fail(errs.Wrap(errs.Internal, err, "无法设置副本文件的大小").WithOutput(fmt.Sprintf("%s: %v", to, err)))
	}
	if err := out.Sync(); err != nil {
		return fail(errs.Wrap(errs.Internal, err, "无法确认副本文件已保存").WithOutput(fmt.Sprintf("%s: %v", to, err)))
	}
	if implicit {
		if n, ok := win.ImplicitSparseSize(to); !ok || n > allocated {
			return fail(errs.New(errs.PrecheckFailed, "无法确认副本文件已保存").WithOutput(to))
		}
	}
	if err := out.Close(); err != nil {
		return true, errs.Wrap(errs.Internal, err, "未能完整写入副本文件").WithOutput(fmt.Sprintf("%s: %v", to, err))
	}
	return true, nil
}

func occupied(path string) (uint64, error) { return host.AllocatedFileBytes(path) }

// Without an extent map, read every byte and only skip verified zeroes.
// Coalesce adjacent nonzero pages and never write beyond the source budget.
func copyNonzeroPages(ctx context.Context, in, out *os.File, logical, budget int64, buf []byte, added func(int64)) error {
	const page = 4096
	var zero [page]byte
	if len(buf) > page {
		buf = buf[:len(buf)/page*page]
	}
	for off := int64(0); off < logical; {
		if err := contract.CtxErr(ctx); err != nil {
			return err
		}
		chunk := buf[:min(int64(len(buf)), logical-off)]
		if _, err := in.ReadAt(chunk, off); err != nil {
			return errs.Wrap(errs.Internal, err, "未能完整读取原文件").WithOutput(in.Name() + ": " + err.Error())
		}
		for pos := 0; pos < len(chunk); {
			start := pos
			for pos < len(chunk) {
				end := min(pos+page, len(chunk))
				if bytes.Equal(chunk[pos:end], zero[:end-pos]) {
					break
				}
				pos = end
			}
			if pos > start {
				if err := contract.CtxErr(ctx); err != nil {
					return err
				}
				n := int64(pos - start)
				if n > budget {
					return errs.New(errs.PrecheckFailed, "实例配置已变更，请重新复制").WithOutput(in.Name())
				}
				if _, err := out.WriteAt(chunk[start:pos], off+int64(start)); err != nil {
					return errs.Wrap(errs.Internal, err, "未能完整写入副本文件").WithOutput(out.Name() + ": " + err.Error())
				}
				added(n)
				budget -= n
			}
			pos += page // skip the zero page that ended this run
		}
		off += int64(len(chunk))
	}
	return nil
}
