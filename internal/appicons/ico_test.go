package appicons

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// iconPictures checks an icon file of every size of icoEdges and returns its pictures.
func iconPictures(t *testing.T, icon []byte) map[int]*image.NRGBA {
	t.Helper()
	le := binary.LittleEndian
	if len(icon) < 6 || le.Uint16(icon) != 0 || le.Uint16(icon[2:]) != 1 || int(le.Uint16(icon[4:])) != len(icoEdges) {
		t.Fatalf("header: % x", icon[:min(len(icon), 6)])
	}
	out, next := map[int]*image.NRGBA{}, 6+16*len(icoEdges)
	for k, edge := range icoEdges {
		entry := icon[6+16*k:]
		if int(entry[0]) != edge%256 || int(entry[1]) != edge%256 || le.Uint16(entry[4:]) != 1 || le.Uint16(entry[6:]) != 32 {
			t.Fatalf("entry of %d: % x", edge, entry[:16])
		}
		size, offset := int(le.Uint32(entry[8:])), int(le.Uint32(entry[12:]))
		if offset != next || offset+size > len(icon) {
			t.Fatalf("size and offset of %d: %d at %d, file of %d", edge, size, offset, len(icon))
		}
		next += size
		picture := icon[offset : offset+size]
		img := image.NewNRGBA(image.Rect(0, 0, edge, edge))
		if edge == 256 {
			// IHDR: eight bits, colour type 6 (with alpha)
			got, err := png.Decode(bytes.NewReader(picture))
			if err != nil || got.Bounds() != img.Bounds() || picture[24] != 8 || picture[25] != 6 {
				t.Fatal(edge, err)
			}
			out[edge] = got.(*image.NRGBA)
			continue
		}
		stride := (edge + 31) / 32 * 4
		if size != 40+4*edge*edge+stride*edge || le.Uint32(picture) != 40 || int(le.Uint32(picture[4:])) != edge ||
			int(le.Uint32(picture[8:])) != 2*edge || le.Uint16(picture[14:]) != 32 || le.Uint32(picture[16:]) != 0 {
			t.Fatalf("bitmap of %d: % x of %d", edge, picture[:40], size)
		}
		mask := picture[40+4*edge*edge:]
		for y := range edge {
			for x := range edge {
				row := edge - 1 - y
				p := picture[40+4*(row*edge+x):]
				img.SetNRGBA(x, y, color.NRGBA{p[2], p[1], p[0], p[3]})
				if masked := mask[row*stride+x/8]&(0x80>>(x%8)) != 0; masked != (p[3] == 0) {
					t.Fatal("mask", edge, x, y)
				}
			}
		}
		out[edge] = img
	}
	if next != len(icon) {
		t.Fatal("more than the pictures", next, len(icon))
	}
	return out
}

func TestICO(t *testing.T) {
	r := testRoot(t)
	instance(t, r, 0, "2026-01-01T00:00:00")
	// an opaque picture: png.Encode leaves its alpha channel out
	data := testPNG(t, IconEdge, 200)
	save(t, r, 0, App{Package: "com.example.a", Icon: data})
	// the file of the format before, with one picture, is not the one
	old := filepath.Join(r.AppIconsDir(), hashOf(data)+".ico")
	if err := os.WriteFile(old, []byte("one picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	path, err := ICO(r, hashOf(data))
	if err != nil || path != filepath.Join(r.AppIconsDir(), hashOf(data)+".ico") {
		t.Fatal(path, err)
	}
	icon, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// filled to the corners at every size
	for edge, img := range iconPictures(t, icon) {
		for y := range edge {
			for x := range edge {
				if got := img.NRGBAAt(x, y); got != (color.NRGBA{200, 0, 0, 255}) {
					t.Fatal(edge, x, y, got)
				}
			}
		}
	}
	// the same again, and a damaged file is written anew
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ICO(r, hashOf(data)); err != nil {
		t.Fatal(err)
	}
	if again, err := os.ReadFile(path); err != nil || !bytes.Equal(again, icon) {
		t.Fatal(len(again), err)
	}
	// a shortcut keeps naming the file when no list names the picture any more
	save(t, r, 0, App{Package: "com.example.b", Icon: testPNG(t, IconEdge, 1)})
	if _, err := os.Stat(filepath.Join(r.AppIconsDir(), hashOf(data)+".png")); err == nil {
		t.Fatal("the picture was not collected")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("the icon file was collected:", err)
	}
	if _, err := ICO(r, hashOf(data)); err == nil {
		t.Fatal("an icon of a picture that is gone")
	}
}

func TestEncodeICO(t *testing.T) {
	// another format the standard library reads
	var other bytes.Buffer
	if err := jpeg.Encode(&other, image.NewGray(image.Rect(0, 0, 256, 256)), nil); err != nil {
		t.Fatal(err)
	}
	icon, err := encodeICO(other.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	iconPictures(t, icon)

	// the left half red, the right half not seen but green underneath: the parts stay where they are, and no green
	// comes into what is mixed at the edge between them
	half := image.NewNRGBA(image.Rect(0, 0, IconEdge, IconEdge))
	for y := range IconEdge {
		for x := range IconEdge {
			if x < IconEdge/2+1 {
				half.SetNRGBA(x, y, color.NRGBA{255, 0, 0, 255})
			} else {
				half.SetNRGBA(x, y, color.NRGBA{0, 255, 0, 0})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, half); err != nil {
		t.Fatal(err)
	}
	if icon, err = encodeICO(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
	for edge, img := range iconPictures(t, icon) {
		if l, r := img.NRGBAAt(0, edge-1), img.NRGBAAt(edge-1, 0); l != (color.NRGBA{255, 0, 0, 255}) || r.A != 0 {
			t.Fatal(edge, l, r)
		}
		for x := range edge {
			if p := img.NRGBAAt(x, edge/2); p.A != 0 && (p.R != 255 || p.G != 0) {
				t.Fatal(edge, x, p)
			}
		}
	}

	for name, bad := range map[string][]byte{"not a picture": []byte("x"), "cut off": testPNG(t, IconEdge, 1)[:60], "too large": testPNG(t, 257, 1)} {
		if _, err := encodeICO(bad); err == nil {
			t.Error(name)
		}
	}
}
