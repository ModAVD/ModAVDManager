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
		return errs.Wrap(errs.Internal, err, fmt.Sprintf("读不了 %s：%v", from, err))
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return errs.Wrap(errs.Internal, err, fmt.Sprintf("写不了 %s：%v", to, err))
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
				return fail(errs.Wrap(errs.Internal, werr, fmt.Sprintf("写 %s 失败：%v", to, werr)))
			}
			added(int64(n))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fail(errs.Wrap(errs.Internal, rerr, fmt.Sprintf("读 %s 失败：%v", from, rerr)))
		}
	}
	if err := out.Sync(); err != nil {
		return fail(errs.Wrap(errs.Internal, err, fmt.Sprintf("刷新 %s 失败：%v", to, err)))
	}
	if err := out.Close(); err != nil {
		return errs.Wrap(errs.Internal, err, fmt.Sprintf("写 %s 失败：%v", to, err))
	}
	return nil
}
