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

// withAlpha keeps png.Encode from leaving out the alpha channel of an opaque picture: Windows takes 32-bit pictures
// in an icon file.
type withAlpha struct{ *image.NRGBA }

func (withAlpha) Opaque() bool { return false }

// encodeICO makes an icon file of one picture: the header, and the whole picture as a PNG.
func encodeICO(data []byte) ([]byte, error) {
	// The size first, as in validIcon.
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxICOEdge || cfg.Height > maxICOEdge {
		return nil, fmt.Errorf("picture of %d×%d does not fit an icon", cfg.Width, cfg.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	img := image.NewNRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
	draw.Draw(img, img.Bounds(), src, src.Bounds().Min, draw.Src)
	var picture bytes.Buffer
	if err := png.Encode(&picture, withAlpha{img}); err != nil {
		return nil, err
	}
	// ICONDIR (reserved, type 1 = icon, one image) and ICONDIRENTRY (width, height, colors, reserved, planes, bits,
	// size, offset); a width or height of 256 is written as 0.
	icon := []byte{0, 0, 1, 0, 1, 0, byte(cfg.Width), byte(cfg.Height), 0, 0, 1, 0, 32, 0}
	icon = binary.LittleEndian.AppendUint32(icon, uint32(picture.Len()))
	icon = binary.LittleEndian.AppendUint32(icon, uint32(len(icon)+4))
	return append(icon, picture.Bytes()...), nil
}
