package ui

import (
	"bytes"
	"image/color"
	"image/png"
	"strconv"
	"testing"
)

func TestSharedFramePNG(t *testing.T) {
	f := sharedFrame{
		pixels: []byte{
			40, 20, 1, 0, 40, 20, 2, 0, 40, 20, 3, 0, 99, 99, 99, 99,
			40, 20, 4, 7, 40, 20, 5, 7, 40, 20, 6, 7, 99, 99, 99, 99,
		},
		width: 3, height: 2, stride: 16,
	}
	for _, tc := range []struct {
		name          string
		rotation      displayRotation
		width, height int
		red           []byte
	}{
		{"natural", rotation0, 3, 2, []byte{1, 2, 3, 4, 5, 6}},
		{"counterclockwise", rotation90, 2, 3, []byte{3, 6, 2, 5, 1, 4}},
		{"upside down", rotation180, 3, 2, []byte{6, 5, 4, 3, 2, 1}},
		{"clockwise", rotation270, 2, 3, []byte{4, 1, 5, 2, 6, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := f.png(tc.rotation, 0)
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds().Dx() != tc.width || img.Bounds().Dy() != tc.height {
				t.Fatalf("bounds %v", img.Bounds())
			}
			for i, r := range tc.red {
				x, y := i%tc.width, i/tc.width
				want := color.RGBA{R: r, G: 20, B: 40, A: 255}
				if got := color.RGBAModel.Convert(img.At(x, y)); got != want {
					t.Errorf("(%d,%d) = %v, want %v", x, y, got, want)
				}
			}
		})
	}
	for _, bad := range []sharedFrame{
		{pixels: f.pixels, width: 0, height: 2, stride: 16},
		{pixels: f.pixels, width: 3, height: 2, stride: 11},
		{pixels: f.pixels[:31], width: 3, height: 2, stride: 16},
	} {
		if _, err := bad.png(rotation0, 0); err == nil {
			t.Errorf("accepted dimensions %dx%d with stride %d and %d bytes", bad.width, bad.height, bad.stride, len(bad.pixels))
		}
	}
}

func TestSharedFrameThumbnailPNG(t *testing.T) {
	f := sharedFrame{width: 4, height: 2, stride: 20, pixels: make([]byte, 40)}
	for y := 0; y < f.height; y++ {
		for x := 0; x < f.width; x++ {
			f.pixels[y*f.stride+x*4+2] = byte(10*y + x)
		}
	}
	for _, tc := range []struct {
		rotation      displayRotation
		edge          int
		width, height int
		first, last   byte
	}{
		{rotation0, 2, 2, 1, 11, 13},
		{rotation90, 2, 1, 2, 13, 11},
		{rotation180, 2, 2, 1, 13, 11},
		{rotation270, 2, 1, 2, 11, 13},
		{rotation0, 8, 4, 2, 0, 13},
	} {
		data, err := f.png(tc.rotation, tc.edge)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if bounds := img.Bounds(); bounds.Dx() != tc.width || bounds.Dy() != tc.height {
			t.Errorf("rotation %d, edge %d: got %v, want %dx%d", tc.rotation, tc.edge, bounds, tc.width, tc.height)
			continue
		}
		for _, p := range []struct {
			x, y int
			red  byte
		}{{0, 0, tc.first}, {tc.width - 1, tc.height - 1, tc.last}} {
			want := color.RGBA{R: p.red, A: 255}
			if got := color.RGBAModel.Convert(img.At(p.x, p.y)); got != want {
				t.Errorf("rotation %d, edge %d: (%d,%d) = %v, want %v", tc.rotation, tc.edge, p.x, p.y, got, want)
			}
		}
	}
}

func BenchmarkSharedFramePNG(b *testing.B) {
	const width, height = 1280, 720
	f := sharedFrame{width: width, height: height, stride: width * 4, pixels: make([]byte, width*height*4)}
	for y := range height {
		for x := range width {
			p := f.pixels[y*f.stride+x*4:]
			p[0], p[1], p[2] = byte(x+y), byte(y), byte(x/3^y/4)
		}
	}
	for _, edge := range []int{0, 512} {
		b.Run("edge="+strconv.Itoa(edge), func(b *testing.B) {
			b.ReportAllocs()
			var size int
			for b.Loop() {
				data, err := f.png(rotation0, edge)
				if err != nil {
					b.Fatal(err)
				}
				size = len(data)
			}
			b.ReportMetric(float64(size), "B/png")
		})
	}
}
