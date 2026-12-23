//go:build windows

package win

import (
	"image"
	"image/color"
	"image/draw"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/theme"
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
	// The replacement can appear before Qt publishes the content inset.
	var takingOver uintptr
	h.on(func(o *Overlay) {
		o.Sync([]CoverSpec{{Owner: f.Main, Rect: frame, Show: true, Main: true}})
		takingOver = o.CoverOf(f.Main)
	})
	checkHeader(takingOver)
}

// Without a capture that fits, the cover draws the title bar itself, in the emulator title bar's palette of now.
func TestDetachedBootCoverDrawsHeaderInPalette(t *testing.T) {
	f := startFakeEmulator(t)
	frame := GeometryOf(f.Main).Client
	const strip = 32
	body := color.RGBA{B: 231, A: 255}
	var pal atomic.Pointer[theme.Palette]
	pal.Store(&theme.DarkPalette)
	h := startOverlay(t, OverlayOptions{
		Paint: func(c *Canvas, _ bool) {
			w, height := c.Size()
			img := image.NewRGBA(image.Rect(0, 0, w, height))
			draw.Draw(img, img.Bounds(), image.NewUniform(body), image.Point{}, draw.Src)
			c.Image(img)
		},
		Palette: func() theme.Palette { return *pal.Load() },
	})
	var detached uintptr
	h.on(func(o *Overlay) {
		// the old window was remembered, but its capture never came (a blank GPU surface)
		o.header.source = bootHeaderSource{owner: f.Main, pid: f.PID, width: frame.Width(), height: frame.Height(), strip: strip, dpi: 96}
		o.header.title = "mas_0"
		o.Sync([]CoverSpec{{Rect: frame, Main: true, Show: true}})
		detached = o.CoverOf(0)
	})
	rgb := func(v uint32) color.RGBA { return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255} }
	check := func(want theme.Palette) {
		t.Helper()
		img, ok := CapturePixels(detached, false)
		if !ok {
			t.Fatal("could not read the cover")
		}
		w := frame.Width()
		if top, left, below := img.RGBAAt(w-3, 2), img.RGBAAt(3, strip-1), img.RGBAAt(w-3, strip); top != rgb(want.Background) ||
			left != rgb(want.Background) || below != body {
			t.Errorf("bar %v / %v, body %v; want bar %v", top, left, below, rgb(want.Background))
		}
		// the title is written in the palette's text colour, after the room of the icon
		textLeft, _, _ := headerLayout(strip, 0, 96)
		found := false
		for y := 0; y < strip && !found; y++ {
			for x := textLeft; x < min(w, textLeft+60); x++ {
				if c := img.RGBAAt(x, y); c != rgb(want.Background) {
					found = true
					break
				}
			}
		}
		if !found {
			t.Error("no title drawn")
		}
		for y := 0; y < strip; y++ {
			for x := 0; x < textLeft-1; x++ {
				if c := img.RGBAAt(x, y); c != rgb(want.Background) {
					t.Fatalf("(%d,%d) = %v before the title", x, y, c)
				}
			}
		}
	}
	check(theme.DarkPalette)
	pal.Store(&theme.LightPalette) // Windows switched its app mode (system)
	h.on(func(o *Overlay) { o.Invalidate() })
	check(theme.LightPalette)
}

func TestHeaderLayout(t *testing.T) {
	for _, c := range []struct {
		strip, over, dpi, left, px int
		bold                       bool
	}{
		// the classic engine's 32 px at 100, 125, 150 and 200 %
		{32, 0, 96, 34, 12, false}, {40, 0, 120, 43, 15, false}, {48, 0, 144, 51, 18, false}, {64, 0, 192, 68, 24, false},
		{8, 0, 96, 9, 6, false},
		// the same in a maximized window: as high as the new engine's, but for what hangs over the screen's edge
		{40, 8, 96, 43, 15, false}, {50, 10, 120, 53, 19, false}, {60, 12, 144, 64, 23, false}, {76, 12, 192, 81, 29, false},
		// the new engine's 40 px, then maximized
		{40, 0, 96, 44, 14, true}, {50, 0, 120, 55, 18, true}, {60, 0, 144, 66, 21, true}, {80, 0, 192, 88, 28, true},
		{48, 8, 96, 44, 14, true}, {60, 10, 120, 55, 18, true}, {72, 12, 144, 66, 21, true}, {92, 12, 192, 88, 28, true},
	} {
		if l, px, bold := headerLayout(c.strip, c.over, c.dpi); l != c.left || px != c.px || bold != c.bold {
			t.Errorf("strip %d, %d of it over the edge, at %d DPI: title at %d, %d px, bold %v; want %+v", c.strip, c.over, c.dpi, l, px, bold, c)
		}
	}
}
