package appicons

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif" // what image.Decode reads besides PNG
	_ "image/jpeg"
	"image/png"
	"path/filepath"

	"modavd/internal/root"
)

// maxICOEdge is the largest picture an icon file can name.
const maxICOEdge = 256

// icoEdges are the pictures of an icon file: what the desktop and its lists show at the usual scalings. Without the one
// of 256 the large views of Explorer show a small picture in a frame.
var icoEdges = []int{16, 24, 32, 48, 64, 96, 128, maxICOEdge}

// ICO is the stored picture with that SHA-256 as a Windows icon file beside it, <hash>.ico, for a shortcut on the
// desktop; it is written when it is not there. collect leaves these files alone, also once no list names the picture:
// a shortcut keeps naming its file.
func ICO(r *root.Root, hash string) (string, error) {
	data, err := Image(r, hash)
	if err != nil {
		return "", err
	}
	icon, err := encodeICO(data)
	if err != nil {
		return "", err
	}
	unlock, err := r.LockAppIcons()
	if err != nil {
		return "", err
	}
	defer unlock()
	path := filepath.Join(r.AppIconsDir(), hash+".ico")
	if old, err := root.ReadFileShared(path); err != nil || !bytes.Equal(old, icon) {
		if err := writeFile(path, icon); err != nil {
			return "", err
		}
	}
	return path, nil
}

// encodeICO makes an icon file of the picture at every size of icoEdges. The one of 256 is a PNG, the smaller ones are
// bitmaps: Windows reads PNG in an icon file since Vista, but that is meant for the large picture, and not everything
// that reads icons takes it for the small ones.
func encodeICO(data []byte) ([]byte, error) {
	// The size first, as in validIcon.
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxICOEdge || cfg.Height > maxICOEdge {
		return nil, fmt.Errorf("picture of %d×%d does not fit an icon", cfg.Width, cfg.Height)
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	src := image.NewRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
	draw.Draw(src, src.Bounds(), decoded, decoded.Bounds().Min, draw.Src)

	// ICONDIR (reserved, type 1 = icon, number of pictures), one ICONDIRENTRY each (width, height, colors, reserved,
	// planes, bits, size, offset; a width or height of 256 is written as 0), then the pictures.
	le := binary.LittleEndian
	icon := le.AppendUint16([]byte{0, 0, 1, 0}, uint16(len(icoEdges)))
	offset := len(icon) + 16*len(icoEdges)
	var pictures []byte
	for _, edge := range icoEdges {
		img := resize(src, edge)
		var picture []byte
		if edge < maxICOEdge {
			picture = iconBitmap(img)
		} else {
			var buf bytes.Buffer
			if err := png.Encode(&buf, withAlpha{img}); err != nil {
				return nil, err
			}
			picture = buf.Bytes()
		}
		icon = append(icon, byte(edge), byte(edge), 0, 0, 1, 0, 32, 0)
		icon = le.AppendUint32(icon, uint32(len(picture)))
		icon = le.AppendUint32(icon, uint32(offset+len(pictures)))
		pictures = append(pictures, picture...)
	}
	return append(icon, pictures...), nil
}

// withAlpha keeps png.Encode from leaving out the alpha channel of an opaque picture: Windows takes 32-bit pictures
// in an icon file.
type withAlpha struct{ *image.NRGBA }

func (withAlpha) Opaque() bool { return false }

// iconBitmap is a square picture as an icon file holds a bitmap: BITMAPINFOHEADER with twice the height, the pixels as
// BGRA from the bottom row up, and a mask of one bit per pixel, set where nothing shows, in rows of whole 32-bit words.
func iconBitmap(img *image.NRGBA) []byte {
	edge := img.Rect.Dx()
	stride := (edge + 31) / 32 * 4
	le := binary.LittleEndian
	out := le.AppendUint32(nil, 40)
	out = le.AppendUint32(out, uint32(edge))
	out = le.AppendUint32(out, uint32(2*edge))
	out = le.AppendUint16(out, 1)
	out = le.AppendUint16(out, 32)
	out = append(out, make([]byte, 24)...) // no compression, and nothing else that has to be said
	mask := make([]byte, stride*edge)
	for row := range edge {
		for x := range edge {
			p := img.NRGBAAt(x, edge-1-row)
			out = append(out, p.B, p.G, p.R, p.A)
			if p.A == 0 {
				mask[row*stride+x/8] |= 0x80 >> (x % 8)
			}
		}
	}
	return append(out, mask...)
}

// tap is how much of the source pixel at counts for a pixel of the result.
type tap struct {
	at     int
	weight float64
}

// taps says for each of to pixels in a line which of from pixels make it: the ones it covers, by how much of them, when
// the line gets shorter, and the two nearest when it gets longer.
func taps(from, to int) [][]tap {
	out := make([][]tap, to)
	scale := float64(from) / float64(to)
	for i := range out {
		if to < from {
			lo, hi := float64(i)*scale, float64(i+1)*scale
			for k := int(lo); k < from && float64(k) < hi; k++ {
				out[i] = append(out[i], tap{k, (min(hi, float64(k+1)) - max(lo, float64(k))) / scale})
			}
			continue
		}
		at := min(max((float64(i)+0.5)*scale-0.5, 0), float64(from-1))
		k := int(at)
		out[i] = []tap{{k, 1 - (at - float64(k))}, {min(k+1, from-1), at - float64(k)}}
	}
	return out
}

// resize is src as a square of edge pixels. It mixes premultiplied colors, so that what is not seen has no part in them.
func resize(src *image.RGBA, edge int) *image.NRGBA {
	across, down := taps(src.Rect.Dx(), edge), taps(src.Rect.Dy(), edge)
	img := image.NewNRGBA(image.Rect(0, 0, edge, edge))
	for y := range edge {
		for x := range edge {
			var sum [4]float64
			for _, v := range down[y] {
				for _, h := range across[x] {
					p := src.Pix[src.PixOffset(h.at, v.at):]
					for c := range sum {
						sum[c] += float64(p[c]) * v.weight * h.weight
					}
				}
			}
			out := img.Pix[img.PixOffset(x, y):]
			if a := sum[3]; a >= 0.5 {
				for c := range 3 {
					out[c] = uint8(min(sum[c]*255/a+0.5, 255))
				}
				out[3] = uint8(min(a+0.5, 255))
			}
		}
	}
	return img
}
