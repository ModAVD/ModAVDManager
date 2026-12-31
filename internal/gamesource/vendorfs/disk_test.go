// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package vendorfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/fstest"
)

var put16 = binary.LittleEndian.PutUint16
var put32 = binary.LittleEndian.PutUint32
var put64 = binary.LittleEndian.PutUint64

// The first Linux partition contains no filesystem. The second holds
// app/base.apk with an extent tree, a hole and an unwritten extent.
func testVolume(largeDescriptors bool) []byte {
	raw := make([]byte, 2<<20)
	put16(raw[510:], 0xaa55)
	raw[450], raw[466] = 0x83, 0x83
	put32(raw[454:], 1)
	put32(raw[458:], 2047)
	put32(raw[470:], 2048)
	put32(raw[474:], 2048)
	p := raw[1<<20:]
	sb := p[1024:]
	put32(sb, 16)
	put32(sb[4:], 256)
	put32(sb[24:], 2)
	put32(sb[32:], 256)
	put32(sb[40:], 16)
	put16(sb[56:], 0xef53)
	put16(sb[58:], 1)
	put16(sb[88:], 256)
	put32(sb[96:], 0x242)
	if largeDescriptors {
		put32(sb[96:], 0x202c2)
		put16(sb[254:], 64)
	}
	put32(p[block+8:], 2)
	header := func(h []byte, n uint16) {
		put16(h, 0xf30a)
		put16(h[2:], n)
		put16(h[4:], 4)
	}
	inode := func(num int, mode uint16, size, b uint32) {
		node := p[2*block+(num-1)*256:]
		put16(node, mode)
		put32(node[4:], size)
		put16(node[26:], 1)
		put32(node[32:], 0x80000)
		h := node[40:]
		header(h, 1)
		if mode == 0x41ed {
			put16(h[16:], 1)
			put32(h[20:], b)
		} else {
			put16(h[6:], 1)
			put32(h[16:], b)
		}
	}
	inode(2, 0x41ed, block, 3)
	inode(3, 0x41ed, block, 4)
	inode(4, 0x81a4, 4*block+3, 5)
	entry := func(off int, num uint32, kind byte, name string, rec uint16) {
		b := p[off:]
		put32(b, num)
		put16(b[4:], rec)
		b[6], b[7] = byte(len(name)), kind
		copy(b[8:], name)
	}
	entry(3*block, 3, 2, "app", block)
	entry(4*block, 5, 7, "link", 12)
	entry(4*block+12, 4, 1, "base.apk", block-12)
	h := p[5*block:]
	header(h, 3)
	run := func(idx int, logical, phys uint32, n uint16) {
		b := h[12+idx*12:]
		put32(b, logical)
		put16(b[4:], n)
		put32(b[8:], phys)
	}
	run(0, 0, 15, 2)
	run(1, 3, 17, 32769)
	run(2, 4, 18, 1)
	copy(p[16*block-2:], "game")
	copy(p[17*block:], "must not leak")
	copy(p[18*block:], "end")
	return raw
}

func vdi(raw []byte) []byte {
	b := make([]byte, len(raw)+1024)
	put32(b[64:], 0xbeda107f)
	put32(b[68:], 0x10001)
	put32(b[72:], 400)
	put32(b[76:], 1)
	put32(b[340:], 512)
	put32(b[344:], 1024)
	put32(b[360:], 512)
	put64(b[368:], uint64(len(raw)))
	put32(b[376:], 1<<20)
	put32(b[384:], 2)
	put32(b[388:], 2)
	put32(b[512:], 1)
	copy(b[1024:], raw[1<<20:])
	copy(b[1024+1<<20:], raw[:1<<20])
	return b
}

func vmdk(raw []byte) []byte {
	const grain = 64 << 10
	b := make([]byte, len(raw)+grain)
	copy(b, "KDMV")
	put32(b[4:], 1)
	put32(b[8:], 3)
	put64(b[12:], uint64(len(raw)/sector))
	put64(b[20:], 128)
	put64(b[28:], 1)
	put64(b[36:], 1)
	put32(b[44:], 512)
	put64(b[56:], 2)
	put64(b[64:], 128)
	copy(b[512:], "parentCID=ffffffff\ncreateType=\"monolithicSparse\"\n")
	put32(b[1024:], 3)
	for j := 0; j < len(raw)/grain; j++ {
		off := len(raw) - j*grain
		put32(b[1536+4*j:], uint32(off/sector))
		copy(b[off:], raw[j*grain:(j+1)*grain])
	}
	return b
}

func TestReadVendorImage(t *testing.T) {
	for _, tt := range []struct {
		name  string
		image []byte
	}{
		{"MuMu", vdi(testVolume(true))}, {"LDPlayer14", vdi(testVolume(false))}, {"LDPlayer9", vmdk(testVolume(false))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fsys, err := openVolume(ctx, bytes.NewReader(tt.image), int64(len(tt.image)))
			if err != nil {
				t.Fatal(err)
			}
			files, err := fs.ReadDir(fsys, "app")
			if err != nil || len(files) != 2 || files[0].Name() != "base.apk" || files[1].Type() != fs.ModeSymlink {
				t.Fatalf("directory: %v %v", files, err)
			}
			name := "app/base.apk"
			st, err := fs.Stat(fsys, name)
			if err != nil || st.Size() != 4*block+3 || !st.Mode().IsRegular() {
				t.Fatalf("stat: %v %v", st, err)
			}
			got, err := fs.ReadFile(fsys, name)
			want := make([]byte, 4*block+3)
			copy(want[block-2:], "game")
			copy(want[4*block:], "end")
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("contents: %d %v", len(got), err)
			}
			f, err := fsys.Open(name)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			var window [9]byte
			if n, err := f.(io.ReaderAt).ReadAt(window[:], block-2); n != len(window) || err != nil || string(window[:4]) != "game" {
				t.Fatalf("random read: %d %q %v", n, window, err)
			}
			for _, bad := range []string{"app/../app", "/app", "app/link", "app/link/base.apk"} {
				if _, err := fsys.Open(bad); err == nil {
					t.Errorf("accepted %s", bad)
				}
			}
			if _, err := fsys.Open("app/none"); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("missing file: %v", err)
			}
			cancel()
			if _, err := f.Read(window[:]); !errors.Is(err, context.Canceled) {
				t.Errorf("read after cancel: %v", err)
			}
		})
	}
}

func TestRejectUnsupportedDisk(t *testing.T) {
	for _, tt := range []struct {
		name   string
		build  func([]byte) []byte
		change func([]byte)
	}{
		{"dirty", vdi, func(b []byte) { b[2048+96] |= 4 }},
		{"encrypted", vdi, func(b []byte) { b[2048+98] |= 1 }},
		{"unhealthy", vdi, func(b []byte) { b[2048+58] = 2 }},
		{"parent", vdi, func(b []byte) { b[424] = 1 }},
		{"invalid block", vdi, func(b []byte) { put32(b[516:], 3) }},
		{"invalid inode table", vdi, func(b []byte) { put32(b[1024+block+8:], 256) }},
		{"bad directory", vdi, func(b []byte) { put16(b[1024+3*block+4:], 0) }},
		{"vmdk parent", vmdk, func(b []byte) { copy(b[512:], "parentCID=00000000") }},
		{"vmdk invalid grain", vmdk, func(b []byte) { put32(b[1536:], 1) }},
		{"vmdk compressed", vmdk, func(b []byte) { b[77] = 1 }},
		{"vmdk dirty", vmdk, func(b []byte) { b[72] = 1 }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := tt.build(testVolume(false))
			tt.change(b)
			if _, err := openVolume(t.Context(), bytes.NewReader(b), int64(len(b))); err == nil {
				t.Fatal("accepted unsupported image")
			}
		})
	}
}

func TestStableRead(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows file sharing")
	}
	name := filepath.Join(t.TempDir(), "data.vdi")
	if err := os.WriteFile(name, vdi(testVolume(false)), 0600); err != nil {
		t.Fatal(err)
	}
	writer := func() (*os.File, error) { return os.OpenFile(name, os.O_WRONLY, 0) }
	_, closer, err := Open(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := writer(); err == nil {
		f.Close()
		t.Error("writer opened during read")
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	w, err := writer()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, c, err := Open(t.Context(), name); err == nil {
		c.Close()
		t.Error("opened for reading during write")
	}
}

func TestVolumeFS(t *testing.T) {
	raw := testVolume(true)
	// Remove the link so that the entire remaining tree can be traversed.
	put32(raw[(1<<20)+4*block:], 0)
	image := vdi(raw)
	v, err := openVolume(t.Context(), bytes.NewReader(image), int64(len(image)))
	if err != nil {
		t.Fatal(err)
	}
	if err := fstest.TestFS(v, "app/base.apk"); err != nil {
		t.Fatal(err)
	}
}

func TestRejectBadFile(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func([]byte)
	}{
		{"symlink marked regular", func(p []byte) { put16(p[2*block+3*256:], 0xa1ff) }},
		{"encrypted inode", func(p []byte) { put32(p[2*block+3*256+32:], 0x80800) }},
		{"unknown directory entry", func(p []byte) { p[4*block+12+7] = 0 }},
		{"empty internal node", func(p []byte) { put16(p[2*block+3*256+42:], 0) }},
		{"empty child leaf", func(p []byte) { put16(p[5*block+2:], 0) }},
		{"impossible node capacity", func(p []byte) { put16(p[2*block+3*256+44:], 5) }},
		{"bad child", func(p []byte) { put32(p[2*block+3*256+40+16:], 256) }},
		{"overlap", func(p []byte) { put32(p[5*block+24:], 1) }},
		{"bad extent", func(p []byte) { put32(p[5*block+20:], 255) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw := testVolume(true)
			tt.change(raw[1<<20:])
			image := vdi(raw)
			v, err := openVolume(t.Context(), bytes.NewReader(image), int64(len(image)))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fs.ReadFile(v, "app/base.apk"); err == nil {
				t.Fatal("read from malformed inode")
			}
		})
	}
}

func TestCaseMismatchIsNotAnAbsentResource(t *testing.T) {
	image := vdi(testVolume(true))
	v, err := openVolume(t.Context(), bytes.NewReader(image), int64(len(image)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fs.Stat(v, "App"); !errors.Is(err, errExt4) {
		t.Fatal(err)
	}
	if _, err = fs.Stat(v, "missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}
