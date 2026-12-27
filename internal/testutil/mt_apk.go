package testutil

import (
	"archive/zip"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// ManifestAPK writes a small unsigned test archive with Android's binary XML,
// only for parser and installer-boundary tests; it is never a real guest app.
func ManifestAPK(t *testing.T, name, pkg string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	WriteManifestAPK(t, path, pkg)
	return path
}

func WriteManifestAPK(t *testing.T, path, pkg string) {
	t.Helper()
	u16 := func(b []byte, n uint16) []byte { return binary.LittleEndian.AppendUint16(b, n) }
	u32 := func(b []byte, n uint32) []byte { return binary.LittleEndian.AppendUint32(b, n) }
	chunk := func(typ, hz uint16, header, body []byte) []byte {
		b := u16(nil, typ)
		b = u16(b, hz)
		b = u32(b, uint32(8+len(header)+len(body)))
		return append(append(b, header...), body...)
	}
	ss := []string{"manifest", "package", pkg, "versionCode"}
	var data, offsets []byte
	for _, s := range ss {
		if len(s) >= 128 {
			t.Fatal("test string too long")
		}
		offsets = u32(offsets, uint32(len(data)))
		data = append(data, byte(len(s)), byte(len(s)))
		data = append(data, []byte(s)...)
		data = append(data, 0)
	}
	for len(data)%4 != 0 {
		data = append(data, 0)
	}
	h := u32(nil, uint32(len(ss)))
	h = u32(h, 0)
	h = u32(h, 0x100)
	h = u32(h, uint32(28+len(offsets)))
	h = u32(h, 0)
	body := chunk(0x0001, 28, h, append(offsets, data...))
	ids := u32(nil, 0)
	ids = u32(ids, 0)
	ids = u32(ids, 0)
	ids = u32(ids, 0x0101021b)
	body = append(body, chunk(0x0180, 8, nil, ids)...)
	no := uint32(0xffffffff)
	h = u32(u32(nil, 1), no)
	ext := u32(u32(nil, no), 0)
	ext = u16(ext, 20)
	ext = u16(ext, 20)
	ext = u16(ext, 2)
	ext = u16(ext, 0)
	ext = u16(ext, 0)
	ext = u16(ext, 0)
	attr := func(b []byte, name, raw uint32, typ byte, val uint32) []byte {
		b = u32(b, no)
		b = u32(b, name)
		b = u32(b, raw)
		b = u16(b, 8)
		b = append(b, 0, typ)
		return u32(b, val)
	}
	ext = attr(ext, 1, 2, 0x03, 2)
	ext = attr(ext, 3, no, 0x10, 57)
	body = append(body, chunk(0x0102, 16, h, ext)...)
	body = append(body, chunk(0x0103, 16, h, u32(u32(nil, no), 0))...)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create("AndroidManifest.xml")
	if err != nil {
		f.Close()
		t.Fatal(err)
	}
	if _, err = w.Write(chunk(3, 8, nil, body)); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}
