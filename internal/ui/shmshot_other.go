//go:build !windows

package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"modavd/internal/adb"
	"modavd/internal/errs"
)

const sharedMemoryScreenshots = false

// The stock Preview has no shared video. Retain ADB for its PNGs.
func (s *server) capturePlatformFrame(i int, e *shotEntry, shot *shotImage) ([]byte, string, error) {
	if s.liveScreenshots {
		return s.captureSharedFrame(i, e, shot)
	}
	const timeout = 10 * time.Second
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	res := s.mgr.AdbRun(ctx, adb.RunOptions{Serial: s.mgr.Serial(i), Timeout: timeout, Raw: true},
		"exec-out", "screencap", "-p")
	if res.Code == 0 && bytes.HasPrefix(res.Stdout, []byte("\x89PNG\r\n\x1a\n")) {
		return res.Stdout, "", nil
	}
	if ctx.Err() != nil {
		if s.ctx.Err() != nil {
			return nil, "", errs.New(errs.Canceled, "管理器正在退出")
		}
		return nil, "", errs.Newf(errs.Timeout, "实例 %d 截图超时（%.0f 秒）", i, timeout.Seconds())
	}
	if res.Code != 0 {
		return nil, "", errs.Newf(errs.Internal, "未能获取实例 %d 的画面", i).WithOutput(fmt.Sprintf("exit=%d\n%s", res.Code, clip(res.Out, 300)))
	}
	return nil, "", errs.Newf(errs.Internal, "实例 %d 返回的画面无法显示（%d 字节）", i, len(res.Stdout))
}

// configureScreenshots replaces this stub only for a verified installation.
func shmFrame(rootDir, serial string, _ uint32, _ func(sharedFrame) bool) (sharedFrame, error) {
	return sharedFrame{}, errors.New("shared-memory screenshots are not available on this platform")
}
