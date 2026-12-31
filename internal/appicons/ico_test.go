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

// iconPicture checks the header of a one-picture icon file and returns that picture's PNG.
func iconPicture(t *testing.T, icon []byte, edge int) []byte {
	t.Helper()
	le := binary.LittleEndian
	if len(icon) < 22 || le.Uint16(icon) != 0 || le.Uint16(icon[2:]) != 1 || le.Uint16(icon[4:]) != 1 {
		t.Fatalf("header: % x", icon[:min(len(icon), 22)])
	}
	if int(icon[6]) != edge%256 || int(icon[7]) != edge%256 || le.Uint16(icon[10:]) != 1 || le.Uint16(icon[12:]) != 32 {
		t.Fatalf("entry: % x", icon[6:22])
	}
	if int(le.Uint32(icon[14:])) != len(icon)-22 || le.Uint32(icon[18:]) != 22 {
		t.Fatalf("size and offset: % x, file of %d", icon[14:22], len(icon))
	}
	picture := icon[22:]
	if cfg, err := png.DecodeConfig(bytes.NewReader(picture)); err != nil || cfg.Width != edge || cfg.Height != edge {
		t.Fatal(cfg, err)
	}
	// IHDR: eight bits, colour type 6 (with alpha)
	if picture[24] != 8 || picture[25] != 6 {
		t.Fatalf("bits %d, colour type %d", picture[24], picture[25])
	}
	return picture
}

func TestICO(t *testing.T) {
	r := testRoot(t)
	instance(t, r, 0, "2026-01-01T00:00:00")
	// an opaque picture: png.Encode leaves its alpha channel out
	data := testPNG(t, IconEdge, 200)
	save(t, r, 0, App{Package: "com.example.a", Icon: data})
	path, err := ICO(r, hashOf(data))
	if err != nil || path != filepath.Join(r.AppIconsDir(), hashOf(data)+".ico") {
		t.Fatal(path, err)
	}
	icon, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(iconPicture(t, icon, IconEdge)))
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(img.At(3, 3)); got != (color.NRGBA{200, 0, 0, 255}) {
		t.Fatal(got)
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
	// another format the standard library reads becomes a PNG
	var other bytes.Buffer
	if err := jpeg.Encode(&other, image.NewGray(image.Rect(0, 0, 256, 256)), nil); err != nil {
		t.Fatal(err)
	}
	icon, err := encodeICO(other.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	iconPicture(t, icon, 256)
	for name, bad := range map[string][]byte{"not a picture": []byte("x"), "cut off": testPNG(t, IconEdge, 1)[:60], "too large": testPNG(t, 257, 1)} {
		if _, err := encodeICO(bad); err == nil {
			t.Error(name)
		}
	}
}
