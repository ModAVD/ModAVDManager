package disk

import (
	"context"
	"fmt"
	"io"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"os"
)

// copyFileSync copies one file (a new file at to) and flushes it to disk; added is called with each chunk's size.
func CopyFileSync(ctx context.Context, from, to string, buf []byte, added func(int64)) error {
	in, err := os.Open(from)
	if err != nil {
		return errs.Wrap(errs.Internal, err, "无法读取原文件").WithOutput(fmt.Sprintf("%s: %v", from, err))
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return errs.Wrap(errs.Internal, err, "无法创建副本文件").WithOutput(fmt.Sprintf("%s: %v", to, err))
	}
	fail := func(err error) error {
		out.Close()
		return err
	}
	for {
		if err := contract.CtxErr(ctx); err != nil {
			return fail(err)
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return fail(errs.Wrap(errs.Internal, werr, "未能完整写入副本文件").WithOutput(fmt.Sprintf("%s: %v", to, werr)))
			}
			added(int64(n))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fail(errs.Wrap(errs.Internal, rerr, "未能完整读取原文件").WithOutput(fmt.Sprintf("%s: %v", from, rerr)))
		}
	}
	if err := out.Sync(); err != nil {
		return fail(errs.Wrap(errs.Internal, err, "无法确认副本文件已保存").WithOutput(fmt.Sprintf("%s: %v", to, err)))
	}
	if err := out.Close(); err != nil {
		return errs.Wrap(errs.Internal, err, "未能完整写入副本文件").WithOutput(fmt.Sprintf("%s: %v", to, err))
	}
	return nil
}
