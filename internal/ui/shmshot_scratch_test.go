// SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"bytes"
	"runtime"
	"sync"
	"testing"
)

func TestFrameBufferOwnership(t *testing.T) {
	var frame sharedFrame
	frame.pixels, frame.scratch = frameBuffer(mxFmtBGRA, 256)
	held := frame.scratch
	if held == nil {
		t.Fatal("missing BGRA scratch")
	}
	for i := range frame.pixels {
		frame.pixels[i] = 0x7f
	}
	frame.releasePixels()
	if frame.pixels != nil || frame.scratch != nil {
		t.Fatal("released frame still refers to storage")
	}
	frame.releasePixels()

	raw, token := frameBuffer(mxFmtRGBA, 64)
	if token != nil || len(raw) != 64 || !bytes.Equal(raw, make([]byte, 64)) {
		t.Fatal("raw pixels must be independent")
	}
	next, token := frameBuffer(mxFmtBGRA, 128)
	if token != held || len(next) != 128 || !bytes.Equal(next, make([]byte, 128)) {
		t.Fatal("smaller capture did not reuse a cleared buffer")
	}
	other, second := frameBuffer(mxFmtBGRA, 128)
	if token == second || &next[0] == &other[0] {
		t.Fatal("two live captures share storage")
	}
	if _, big := frameBuffer(mxFmtBGRA, maxShotScratch+1); big != nil {
		t.Fatal("oversized frame is cacheable")
	}
	runtime.KeepAlive(held)
}

func TestConcurrentFrameEncoding(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			width, height := 61+i, 37+i
			stride := width*4 + 12
			orig := sharedFrame{width: width, height: height, stride: stride, pixels: make([]byte, stride*height)}
			for j := range orig.pixels {
				orig.pixels[j] = byte(17*i + j)
			}
			rotation := displayRotation(i % 4)
			edge := []int{0, 32}[i/4]
			want, err := orig.png(rotation, edge)
			if err != nil {
				t.Error(err)
				return
			}
			var previous []byte
			for range 20 {
				f := orig
				f.pixels, f.scratch = frameBuffer(mxFmtBGRA, len(orig.pixels))
				copy(f.pixels, orig.pixels)
				data, err := f.png(rotation, edge)
				if err != nil || f.pixels != nil || !bytes.Equal(data, want) || previous != nil && !bytes.Equal(previous, want) {
					t.Errorf("capture %d failed, changed a PNG or retained borrowed pixels: %v", i, err)
					return
				}
				previous = data
			}
		})
	}
	wg.Wait()
}

// Include the buffer the Windows capture DLL fills; BenchmarkSharedFramePNG
// starts with an already allocated frame and only measures conversion.
func BenchmarkThumbnailCopyAndEncode(b *testing.B) {
	const width, height = 1920, 1080
	source := make([]byte, width*height*4)
	for i := range source {
		source[i] = byte(i/19 + i/307)
	}
	b.ReportAllocs()
	for b.Loop() {
		frame := sharedFrame{width: width, height: height, stride: width * 4}
		frame.pixels, frame.scratch = frameBuffer(mxFmtBGRA, len(source))
		copy(frame.pixels, source)
		if _, err := frame.png(rotation0, 512); err != nil {
			b.Fatal(err)
		}
	}
}
