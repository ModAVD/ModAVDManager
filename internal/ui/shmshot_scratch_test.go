// SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"bytes"
	"runtime"
	"sync"
	"testing"
	"weak"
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

	var raw sharedFrame
	raw.pixels, raw.scratch = frameBuffer(mxFmtRGBA, 64)
	if raw.scratch != held || !bytes.Equal(raw.pixels, make([]byte, 64)) {
		t.Fatal("raw capture did not reuse a cleared buffer")
	}
	peer, peerToken := frameBuffer(mxFmtBGRA, 64)
	if peerToken == raw.scratch || &peer[0] == &raw.pixels[0] {
		t.Fatal("thumbnail and live raw capture share storage")
	}
	raw.releasePixels()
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

//go:noinline
func releaseRawFrameForGC(t *testing.T) {
	f := sharedFrame{}
	f.pixels, f.scratch = frameBuffer(mxFmtRGBA, 64<<10)
	if f.scratch == nil {
		t.Fatal("missing raw slot")
	}
	f.releasePixels()
}

func TestIdleRawFrameBufferCollectible(t *testing.T) {
	shotScratch.Lock()
	shotScratch.spare = weak.Pointer[[]byte]{}
	shotScratch.Unlock()
	releaseRawFrameForGC(t)
	for i := 0; i < 5; i++ {
		runtime.GC()
		shotScratch.Lock()
		empty := shotScratch.spare.Value() == nil
		shotScratch.Unlock()
		if empty {
			return
		}
	}
	t.Fatal("idle weak slot retained pixels")
}

func TestEncodingImageReuse(t *testing.T) {
	// Keep the offered slice header live while testing a weak reference.
	poison := bytes.Repeat([]byte{0x36}, 128*64*4)
	scaledScratch.put(&poison)
	frame := sharedFrame{width: 128, height: 64, stride: 128*4 + 4}
	frame.pixels = make([]byte, frame.stride*frame.height)
	img, err := frame.upright(rotation90, 64)
	if err != nil {
		t.Fatal(err)
	}
	if img.Stride != 32*4 || len(img.Pix) != 32*64*4 || &img.Pix[0] != &poison[0] {
		t.Fatal("did not reuse the scaled image with the new dimensions")
	}
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 0 || img.Pix[i+1] != 0 || img.Pix[i+2] != 0 || img.Pix[i+3] != 255 {
			t.Fatalf("stale pixel at %d: %v", i, img.Pix[i:i+4])
		}
	}
	peer := encodingImage(32, 64)
	if &peer.Pix[0] == &img.Pix[0] {
		t.Fatal("two live images share pixels")
	}
	releaseEncodingImage(img)
	if img.Pix != nil {
		t.Fatal("pooled encoder could retain image storage")
	}
	runtime.KeepAlive(&poison)
}

func TestEncodingImageLimit(t *testing.T) {
	scaledScratch.take()
	img := encodingImage(thumbnailMaxEdge+1, thumbnailMaxEdge)
	releaseEncodingImage(img)
	if img.Pix != nil || scaledScratch.take() != nil {
		t.Fatal("oversized image retained")
	}
}

//go:noinline
func releaseScaledForGC() {
	releaseEncodingImage(encodingImage(512, 288))
}

func TestIdleEncodingImageCollectible(t *testing.T) {
	releaseScaledForGC()
	for range 5 {
		runtime.GC()
		scaledScratch.Lock()
		empty := scaledScratch.spare.Value() == nil
		scaledScratch.Unlock()
		if empty {
			return
		}
	}
	t.Fatal("idle encoding slot retained pixels")
}

func TestConcurrentThumbnailAndPhoneEncoding(t *testing.T) {
	// Alternate formats and rotations while earlier encoded results are
	// still in use. Each worker has different source data and padding.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			w, h := 71+i, 39+i
			f := sharedFrame{width: w, height: h, stride: 4*w + 8}
			f.pixels = make([]byte, f.stride*h)
			for k := range f.pixels {
				f.pixels[k] = byte(31*i + k)
			}
			angle := displayRotation(i % 4)
			png0, err := f.png(angle, 45)
			if err != nil {
				t.Error(err)
				return
			}
			jpg0, size, err := f.jpeg(angle, 60, 80)
			if err != nil {
				t.Error(err)
				return
			}
			for range 16 {
				jpg, nextSize, e := f.jpeg(angle, 60, 80)
				if e != nil || size != nextSize || !bytes.Equal(jpg, jpg0) {
					t.Errorf("JPEG changed: %v", e)
					return
				}
				data, e := f.png(angle, 45)
				if e != nil || !bytes.Equal(data, png0) {
					t.Errorf("PNG changed: %v", e)
					return
				}
			}
		})
	}
	wg.Wait()
}
