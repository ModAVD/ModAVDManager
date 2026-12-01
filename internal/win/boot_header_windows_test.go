//go:build windows

package win

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"
	"unsafe"
)

func TestDetachedBootCoverKeepsOldHeaderAndContentSize(t *testing.T) {
	f := startFakeEmulator(t)
	frame := GeometryOf(f.Main).Client
	const strip = 32
	bar := color.RGBA{R: 131, A: 255}
	button := color.RGBA{G: 178, A: 255}
	body := color.RGBA{B: 231, A: 255}
	h := startOverlay(t, OverlayOptions{Paint: func(c *Canvas, _ bool) {
		w, height := c.Size()
		img := image.NewRGBA(image.Rect(0, 0, w, height))
		switch height {
		case frame.Height(): // window supplying its title bar for PrintWindow
			draw.Draw(img, img.Bounds(), image.NewUniform(bar), image.Point{}, draw.Src)
			draw.Draw(img, image.Rect(w/2, 0, w, strip), image.NewUniform(button), image.Point{}, draw.Src)
		case frame.Height() - strip:
			draw.Draw(img, img.Bounds(), image.NewUniform(body), image.Point{}, draw.Src)
		}
		c.Image(img)
	}})
	h.on(func(o *Overlay) {
		o.Sync([]CoverSpec{{Owner: f.Main, Rect: frame, Show: true, Main: true}})
		// This off-screen test window answers PrintWindow as Qt would.
		o.header.remember(o.CoverOf(f.Main), strip)
	})
	deadline := time.Now().Add(4 * time.Second)
	for h.o.header.frame.Load() == nil {
		if time.Now().After(deadline) {
			t.Fatal("no header captured")
		}
		time.Sleep(10 * time.Millisecond)
	}
	var detached uintptr
	h.on(func(o *Overlay) {
		o.Sync([]CoverSpec{{Rect: frame, Main: true, Show: true}})
		detached = o.CoverOf(0)
	})
	checkHeader := func(hwnd uintptr) {
		t.Helper()
		img, ok := CapturePixels(hwnd, false)
		if !ok {
			t.Fatal("could not read the cover")
		}
		if left, right, below := img.RGBAAt(3, strip-1), img.RGBAAt(frame.Width()-3, strip-1), img.RGBAAt(3, strip); left != bar || right != button || below != body {
			t.Errorf("cover has header %v, button %v, body %v", left, right, below)
		}
	}
	checkHeader(detached)
	procSetPropW.Call(f.Main, uintptr(unsafe.Pointer(bootContentTop)), strip+1)
	defer procRemovePropW.Call(f.Main, uintptr(unsafe.Pointer(bootContentTop)))
	var takingOver uintptr
	h.on(func(o *Overlay) {
		o.Sync([]CoverSpec{{Owner: f.Main, Rect: frame, Show: true, Main: true}})
		takingOver = o.CoverOf(f.Main)
	})
	checkHeader(takingOver)
}
