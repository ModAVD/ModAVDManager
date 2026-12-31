//go:build darwin && arm64 && cgo

package ui

import (
	"context"

	"modavd/internal/emu"
)

func configureScreenshots(s *server) {
	frames := emu.DarwinFrames(s.root)
	if frames == nil {
		return
	}
	s.liveScreenshots = true
	s.extras = frames.Source()
	context.AfterFunc(s.ctx, frames.Close)
	s.frame = func(_, serial string, format uint32, reuse func(sharedFrame) bool) (sharedFrame, error) {
		frame, release, err := frames.Acquire(serial)
		if err != nil {
			return sharedFrame{}, err
		}
		defer release()
		return captureNativeFrame(format, reuse, func(buf []byte, info *mxFrameInfo) int32 {
			var rc int32
			info.Width, info.Height, info.Stride, info.FrameNumber, info.TimestampUs, rc = frame(format, buf)
			info.Format = format
			return rc
		})
	}
}
