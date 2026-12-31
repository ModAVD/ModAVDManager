package appicons

import (
	"syscall"
	"testing"
	"unsafe"
)

// Windows itself loads the file, at the sizes the desktop shows, and the picture fills each of them.
func TestWindowsLoadsTheICO(t *testing.T) {
	r := testRoot(t)
	instance(t, r, 0, "2026-01-01T00:00:00")
	data := testPNG(t, IconEdge, 200)
	save(t, r, 0, App{Package: "com.example.a", Icon: data})
	path, err := ICO(r, hashOf(data))
	if err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	user32, gdi32 := syscall.NewLazyDLL("user32.dll"), syscall.NewLazyDLL("gdi32.dll")
	load, destroy := user32.NewProc("LoadImageW"), user32.NewProc("DestroyIcon")
	info, getDC, releaseDC := user32.NewProc("GetIconInfo"), user32.NewProc("GetDC"), user32.NewProc("ReleaseDC")
	object, bits, drop := gdi32.NewProc("GetObjectW"), gdi32.NewProc("GetDIBits"), gdi32.NewProc("DeleteObject")
	dc, _, _ := getDC.Call(0)
	defer releaseDC.Call(0, dc)
	for _, edge := range []int{16, 24, 32, 48, 64, 72, 96, 128, 144, 256} {
		const imageIcon, fromFile = 1, 0x10
		h, _, why := load.Call(0, uintptr(unsafe.Pointer(name)), imageIcon, uintptr(edge), uintptr(edge), fromFile)
		if h == 0 {
			t.Fatalf("LoadImageW at %d: %v", edge, why)
		}
		var icon struct { // ICONINFO
			isIcon      int32
			x, y        uint32
			mask, color uintptr
		}
		if ok, _, why := info.Call(h, uintptr(unsafe.Pointer(&icon))); ok == 0 {
			t.Fatal(edge, why)
		}
		var bitmap struct { // BITMAP
			kind, width, height, widthBytes int32
			planes, bitsPixel               uint16
			bits                            uintptr
		}
		object.Call(icon.color, unsafe.Sizeof(bitmap), uintptr(unsafe.Pointer(&bitmap)))
		if int(bitmap.width) != edge || int(bitmap.height) != edge {
			t.Fatalf("asked for %d, got %d×%d", edge, bitmap.width, bitmap.height)
		}
		header := struct { // BITMAPINFOHEADER, the height negative for rows from the top
			size                   uint32
			width, height          int32
			planes, bitCount       uint16
			compression, sizeImage uint32
			x, y                   int32
			used, important        uint32
		}{size: 40, width: int32(edge), height: -int32(edge), planes: 1, bitCount: 32}
		pixels := make([]uint32, edge*edge)
		if n, _, why := bits.Call(dc, icon.color, 0, uintptr(edge), uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&header)), 0); int(n) != edge {
			t.Fatal(edge, n, why)
		}
		for k, p := range pixels {
			// stretching may round by one
			if a, red, other := p>>24, p>>16&0xff, p&0xffff; a < 254 || red < 199 || red > 201 || other != 0 {
				t.Fatalf("%d: pixel %d,%d is %08x", edge, k%edge, k/edge, p)
			}
		}
		drop.Call(icon.color)
		drop.Call(icon.mask)
		destroy.Call(h)
	}
}
