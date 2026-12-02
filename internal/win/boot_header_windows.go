//go:build windows

package win

import (
	"sync/atomic"
	"time"
	"unsafe"
)

// A bridge restart can remove the Qt window before its replacement opens.
// The original title bar includes the instance icon, its title and the actual
// set of buttons for this AVD, in the theme and DPI of the old window.
type bootHeaderSource struct {
	owner                uintptr
	pid                  uint32
	width, height, strip int
}

type bootHeaderFrame struct {
	source bootHeaderSource
	bgra   []byte
}

type bootHeader struct {
	// source and retry are owned by the overlay's window thread.
	source bootHeaderSource
	retry  time.Time
	busy   atomic.Bool
	frame  atomic.Pointer[bootHeaderFrame]
}

func (b *bootHeader) remember(owner uintptr, clientInset int32) {
	g := GeometryOf(owner)
	source := bootHeaderSource{
		owner: owner, pid: WindowProcessID(owner), width: g.Frame.Width(), height: g.Frame.Height(),
		strip: int(g.Client.Top - g.Frame.Top + clientInset),
	}
	if !g.Visible || g.Minimized || source.pid == 0 || source.width < 1 || source.width > 16384 ||
		source.strip < 1 || source.strip >= source.height || source.strip > 512 {
		return
	}
	if source != b.source {
		b.source = source
		b.retry = time.Time{}
	}
	if f := b.frame.Load(); f != nil && f.source == source {
		return
	}
	if time.Now().Before(b.retry) || !b.busy.CompareAndSwap(false, true) {
		return
	}
	b.retry = time.Now().Add(time.Second)
	// PrintWindow waits for the emulator. A hung window must never hold up
	// input release or create an unbounded queue of waiting captures.
	go func() {
		defer b.busy.Store(false)
		if WindowProcessID(owner) != source.pid {
			return
		}
		pixels, ok := captureWindowBGRA(owner, false, source.width, source.strip)
		if !ok || WindowProcessID(owner) != source.pid {
			return
		}
		g := GeometryOf(owner)
		if !g.Visible || g.Minimized || g.Frame.Width() != source.width || g.Frame.Height() != source.height {
			return
		}
		// A successful PrintWindow can still return a blank GPU surface.
		for i := 4; i < len(pixels); i += 4 {
			if pixels[i] != pixels[0] || pixels[i+1] != pixels[1] || pixels[i+2] != pixels[2] {
				b.frame.Store(&bootHeaderFrame{source: source, bgra: pixels})
				return
			}
		}
	}()
}

func (b *bootHeader) paintWithHeader(dc uintptr, c *cover, paint func(*Canvas, bool)) bool {
	f := b.frame.Load()
	if f == nil || f.source != b.source || f.source.width != c.rect.Width() || f.source.height != c.rect.Height() {
		return false
	}
	w, strip := f.source.width, f.source.strip
	body := c.rect.Height() - strip
	if !c.canvas.ensure(dc, w, body) {
		return false
	}
	paint(&c.canvas, true)
	// Paint the boot picture below the captured strip, just like the cover
	// beside the live title bar. Both thus retain their original dimensions.
	procBitBlt.Call(dc, 0, uintptr(strip), uintptr(w), uintptr(body), c.canvas.dc, 0, 0, srcCopy)
	bmi := bitmapInfoHeader{Width: int32(w), Height: -int32(strip), Planes: 1, BitCount: 32, Compression: biRGB}
	bmi.Size = uint32(unsafe.Sizeof(bmi))
	procStretchDIBits.Call(dc, 0, 0, uintptr(w), uintptr(strip), 0, 0, uintptr(w), uintptr(strip),
		uintptr(unsafe.Pointer(&f.bgra[0])), uintptr(unsafe.Pointer(&bmi)), dibRGBColors, srcCopy)
	return true
}
