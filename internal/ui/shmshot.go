package ui

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"sync"
	"unsafe"
	"weak"
)

const (
	mxFmtBGRA = 1
	mxFmtRGBA = 3
)

// PNG keeps its compressor and scanline buffers here across thumbnail captures.
type shotEncoderPool struct{ buffers sync.Pool }

func (p *shotEncoderPool) Get() *png.EncoderBuffer {
	if b := p.buffers.Get(); b != nil {
		return b.(*png.EncoderBuffer)
	}
	return nil
}

func (p *shotEncoderPool) Put(b *png.EncoderBuffer) { p.buffers.Put(b) }

var shotEncoder = png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: &shotEncoderPool{}}

// Reuse native pixels only after the PNG encoder or raw HTTP writer has
// finished reading them. Leave unusually large frames to the GC.
const maxShotScratch = 8 << 20

// Each stage shares one weak slot across all instances. Keep the small
// encoding buffer separate so it cannot evict the native capture buffer.
var shotScratch, scaledScratch shotPixelSlot

type shotPixelSlot struct {
	sync.Mutex
	spare weak.Pointer[[]byte]
}

func (s *shotPixelSlot) take() *[]byte {
	s.Lock()
	b := s.spare.Value()
	s.spare = weak.Pointer[[]byte]{}
	s.Unlock()
	return b
}

func (s *shotPixelSlot) put(b *[]byte) {
	s.Lock()
	s.spare = weak.Make(b)
	s.Unlock()
}

func frameBuffer(format uint32, size int) ([]byte, *[]byte) {
	if (format != mxFmtBGRA && format != mxFmtRGBA) || size > maxShotScratch {
		return make([]byte, size), nil
	}
	b := shotScratch.take()
	if b == nil {
		b = new([]byte)
	}
	if cap(*b) < size {
		*b = make([]byte, size)
	} else {
		// Give the DLL the same zeroed destination as a fresh allocation,
		// including any bytes the previous instance wrote in row padding.
		clear((*b)[:size])
	}
	return (*b)[:size], b
}

type sharedFrame struct {
	pixels                []byte
	scratch               *[]byte
	width, height, stride int
	number                uint32
	timestamp             uint64
	layout                string // stable across ordinary frames, empty while the rotation is unknown
	turning               bool   // a launching app is transformed inside the old display
}

func (f *sharedFrame) releasePixels() {
	if f.scratch != nil {
		shotScratch.put(f.scratch)
		f.scratch, f.pixels = nil, nil
	}
}

func (f sharedFrame) id(angle displayRotation) string {
	if f.timestamp == 0 && f.number == 0 {
		return ""
	}
	id := fmt.Sprintf("%x-%x-%x", f.timestamp, f.number, angle)
	if f.layout != "" {
		id += "-" + f.layout
	}
	return id
}

func (f *sharedFrame) setLayout(rotation shotRotationSample) {
	f.layout = fmt.Sprintf("%x-%x-%x", rotation.revision, f.width, f.height)
}

// Only cache images within the thumbnail size budget. upright overwrites
// every RGBA byte, including alpha, before handing the image to an encoder.
const maxScaledBytes = 4 * thumbnailMaxEdge * thumbnailMaxEdge

func encodingImage(w, h int) *image.RGBA {
	rect := image.Rect(0, 0, w, h)
	if w <= thumbnailMaxEdge && h <= thumbnailMaxEdge {
		size := 4 * w * h
		if b := scaledScratch.take(); b != nil && cap(*b) >= size {
			return &image.RGBA{Pix: (*b)[:size], Stride: 4 * w, Rect: rect}
		}
	}
	return image.NewRGBA(rect)
}

func releaseEncodingImage(img *image.RGBA) {
	pix := img.Pix
	img.Pix = nil
	if pix != nil && cap(pix) <= maxScaledBytes {
		scaledScratch.put(&pix)
	}
}

// upright is the picture turned the way the guest shows it, not larger than edge (0: as large as it is). It is done with
// the frame's pixels.
func (f *sharedFrame) upright(rotation displayRotation, edge int) (*image.RGBA, error) {
	if f.width <= 0 || f.height <= 0 || f.stride/4 < f.width || len(f.pixels)/f.stride < f.height {
		return nil, errors.New("shared frame has a bad size")
	}
	width, height := f.width, f.height
	if longest := max(width, height); edge > 0 && longest > edge {
		width = max(1, width*edge/longest)
		height = max(1, height*edge/longest)
	}
	w, h := width, height
	if rotation == rotation90 || rotation == rotation270 {
		w, h = h, w
	}
	img := encodingImage(w, h)
	dstOrigin, dstPixelStep, dstRowStep := 0, 4, img.Stride
	switch rotation {
	case rotation0:
	case rotation90:
		dstOrigin, dstPixelStep, dstRowStep = (h-1)*img.Stride, -img.Stride, 4
	case rotation180:
		dstOrigin, dstPixelStep, dstRowStep = (h-1)*img.Stride+(w-1)*4, -4, -img.Stride
	case rotation270:
		dstOrigin, dstPixelStep, dstRowStep = (w-1)*4, img.Stride, -4
	default:
		return nil, errors.New("unknown display rotation")
	}
	// Sample the centre of each output pixel directly from the padded BGRA
	// buffer, without allocating a full-size intermediate image.
	columns := make([]int, width)
	for x := range columns {
		columns[x] = (2*x + 1) * f.width / (2 * width) * 4
	}
	for y := 0; y < height; y++ {
		sourceY := (2*y + 1) * f.height / (2 * height)
		src := f.pixels[sourceY*f.stride : sourceY*f.stride+f.width*4]
		pos := dstOrigin + y*dstRowStep
		for _, x := range columns {
			pixel := img.Pix[pos : pos+4]
			pixel[0], pixel[1], pixel[2], pixel[3] = src[x+2], src[x+1], src[x], 0xff
			pos += dstPixelStep
		}
	}
	// Scaling and rotation have finished reading the native copy. Other
	// captures can use it while the independent RGBA image is compressed.
	f.releasePixels()
	return img, nil
}

func (f *sharedFrame) png(rotation displayRotation, edge int) ([]byte, error) {
	img, err := f.upright(rotation, edge)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = shotEncoder.Encode(&b, img)
	data := b.Bytes()
	// The pooled encoder may still reference its last image and writer.
	releaseEncodingImage(img)
	b = bytes.Buffer{}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// jpeg is the picture for a phone, and its size.
func (f *sharedFrame) jpeg(rotation displayRotation, edge, quality int) ([]byte, image.Point, error) {
	img, err := f.upright(rotation, edge)
	if err != nil {
		return nil, image.Point{}, err
	}
	var b bytes.Buffer
	err = jpeg.Encode(&b, img, &jpeg.Options{Quality: quality})
	releaseEncodingImage(img)
	return b.Bytes(), img.Rect.Size(), err
}

const mxOK = 0

type mxFrameInfo struct {
	Size        uint32
	Width       int32
	Height      int32
	Stride      int32
	Format      uint32
	FrameNumber uint32
	TimestampUs uint64
}

// Use the same checked v1 frame layout on Windows and macOS. The probe may
// allow an unchanged frame to be reused without copying the native pixels.
func captureNativeFrame(format uint32, reuse func(sharedFrame) bool, call func([]byte, *mxFrameInfo) int32) (sharedFrame, error) {
	var info mxFrameInfo
	info.Size = uint32(unsafe.Sizeof(info))
	for try := 0; try < 2; try++ { // the screen may change size between the probe and the copy
		if r := call(nil, &info); r != mxOK {
			return sharedFrame{}, fmt.Errorf("modavd_capture (probe): %d", r)
		}
		size := int64(info.Stride) * int64(info.Height)
		if info.Format != format || info.Width <= 0 || info.Height <= 0 || int64(info.Stride) < int64(info.Width)*4 || size > 1<<28 {
			return sharedFrame{}, errors.New("shared frame has a bad size")
		}
		if reuse != nil {
			frame := sharedFrame{
				width: int(info.Width), height: int(info.Height), stride: int(info.Stride),
				number: info.FrameNumber, timestamp: info.TimestampUs,
			}
			if reuse(frame) {
				return frame, nil
			}
		}
		buf, scratch := frameBuffer(format, int(size))
		switch r := call(buf, &info); r {
		case mxOK:
			actualSize := int64(info.Stride) * int64(info.Height)
			if info.Format != format || info.Width <= 0 || info.Height <= 0 || int64(info.Stride) < int64(info.Width)*4 || actualSize > int64(len(buf)) {
				return sharedFrame{}, errors.New("shared frame has a bad size")
			}
			return sharedFrame{
				pixels: buf[:actualSize], scratch: scratch, width: int(info.Width), height: int(info.Height), stride: int(info.Stride),
				number: info.FrameNumber, timestamp: info.TimestampUs,
			}, nil
		case -5: // MODAVD_E_BUFFER: grew in between, probe again
			continue
		default:
			return sharedFrame{}, fmt.Errorf("modavd_capture: %d", r)
		}
	}
	return sharedFrame{}, errors.New("shared frame kept changing size")
}
