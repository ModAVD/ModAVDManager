// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later

// Package vendorfs reads the data partition of stopped MuMu and LDPlayer
// instances. It never mounts an image or follows references to other disks.
package vendorfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"

	"modavd/internal/host"
)

// Open holds a Windows read-only sharing lock until the caller closes the
// returned handle. An existing writer, including a running VM, prevents Open.
func Open(ctx context.Context, filename string) (fs.FS, io.Closer, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	before, err := os.Lstat(filename)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, fs.ErrInvalid
	}
	f, err := host.OpenStableRead(filename)
	if err != nil {
		return nil, nil, err
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		f.Close()
		return nil, nil, fs.ErrInvalid
	}
	volume, err := openVolume(ctx, f, after.Size())
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return volume, f, nil
}

var errDisk = errors.New("invalid or unsupported vendor disk")

const sector = 512

func u16(b []byte) int64 { return int64(binary.LittleEndian.Uint16(b)) }
func u32(b []byte) int64 { return int64(binary.LittleEndian.Uint32(b)) }
func u64(b []byte) int64 { return int64(binary.LittleEndian.Uint64(b)) }

type disk struct {
	ctx         context.Context
	r           io.ReaderAt
	size, grain int64
	// offset returns the file position of the grain, or zero for a hole.
	offset func(int64) (int64, error)
}

func (d *disk) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off > d.size-int64(len(p)) {
		return 0, io.ErrUnexpectedEOF
	}
	done := 0
	for len(p) > 0 {
		if err := d.ctx.Err(); err != nil {
			return done, err
		}
		start, err := d.offset(off / d.grain)
		if err != nil {
			return done, err
		}
		rel := off % d.grain
		n := min(len(p), int(d.grain-rel))
		if start == 0 {
			clear(p[:n])
		} else if got, err := d.r.ReadAt(p[:n], start+rel); err != nil {
			return done + got, err
		}
		done += n
		off += int64(n)
		p = p[n:]
	}
	return done, nil
}

func openVolume(ctx context.Context, r io.ReaderAt, length int64) (*volume, error) {
	var h [sector]byte
	if _, err := r.ReadAt(h[:], 0); err != nil {
		return nil, err
	}
	d := &disk{ctx: ctx, r: r}
	var err error
	switch {
	case u32(h[64:]) == 0xbeda107f:
		err = d.vdi(h[:], length)
	case string(h[:4]) == "KDMV":
		err = d.vmdk(h[:], length)
	default:
		return nil, errDisk
	}
	if err != nil {
		return nil, err
	}
	var mbr [sector]byte
	if _, err := d.ReadAt(mbr[:], 0); err != nil {
		return nil, err
	}
	if u16(mbr[510:]) != 0xaa55 {
		return nil, errDisk
	}
	// Both vendors put small auxiliary partitions before the data partition.
	// Select the largest Linux partition before inspecting its filesystem.
	var start, size int64
	for i := 446; i < 510; i += 16 {
		if mbr[i+4] != 0x83 {
			continue
		}
		off, n := u32(mbr[i+8:])*sector, u32(mbr[i+12:])*sector
		if off == 0 || n == 0 || off > d.size-n {
			return nil, errDisk
		}
		if n > size {
			start, size = off, n
		}
	}
	if size == 0 {
		return nil, errDisk
	}
	return openExt4(ctx, io.NewSectionReader(d, start, size))
}

// Only standalone, dynamically allocated VDI 1.1 images. A differencing
// image must never be treated as a disk with zero-filled parent blocks.
func (d *disk) vdi(h []byte, length int64) error {
	if u32(h[68:]) != 0x10001 || u32(h[72:]) != 400 || u32(h[76:]) != 1 ||
		u32(h[360:]) != sector || u32(h[380:]) != 0 || !bytes.Equal(h[424:456], make([]byte, 32)) {
		return errDisk
	}
	table, data := u32(h[340:]), u32(h[344:])
	d.size, d.grain = u64(h[368:]), u32(h[376:])
	count, allocated := u32(h[384:]), u32(h[388:])
	if d.grain != 1<<20 || d.size <= 0 || d.size > 2<<40 || count != (d.size+d.grain-1)/d.grain ||
		table < sector || table+4*count > data || allocated > count || data+allocated*d.grain > length {
		return errDisk
	}
	blocks := make([]byte, 4*count)
	if _, err := d.r.ReadAt(blocks, table); err != nil {
		return err
	}
	d.offset = func(i int64) (int64, error) {
		b := u32(blocks[i*4:])
		if b >= 0xfffffffe {
			return 0, nil
		}
		if b >= allocated {
			return 0, errDisk
		}
		return data + b*d.grain, nil
	}
	return nil
}

// LDPlayer 9 uses one uncompressed sparse VMDK with an embedded descriptor.
// A grain table covers 32 MiB. Fetch only the tables actually visited.
func (d *disk) vmdk(h []byte, length int64) error {
	sectors, desc, n := u64(h[12:]), u64(h[28:]), u64(h[36:])
	gd, data := u64(h[56:]), u64(h[64:])
	if u32(h[4:]) != 1 || u32(h[8:])&^7 != 0 || h[72] != 0 || u16(h[77:]) != 0 ||
		sectors <= 0 || sectors > 1<<32 || u64(h[20:]) != 128 || u32(h[44:]) != 512 ||
		data <= 0 || data > length/sector || desc < 1 || n < 1 || n > 128 || desc > data-n ||
		gd < desc+n || gd > data-1 {
		return errDisk
	}
	descriptor := make([]byte, n*sector)
	if _, err := d.r.ReadAt(descriptor, desc*sector); err != nil {
		return err
	}
	parent := ""
	for line := range strings.Lines(string(descriptor)) {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "parentcid":
			parent = strings.TrimSpace(value)
		case "parentfilenamehint":
			return errDisk
		}
	}
	if !strings.EqualFold(parent, "ffffffff") {
		return errDisk
	}
	d.size, d.grain = sectors*sector, 128*sector
	count := (sectors + 128*512 - 1) / (128 * 512)
	if gd*sector+4*count > data*sector {
		return errDisk
	}
	directory := make([]byte, 4*count)
	if _, err := d.r.ReadAt(directory, gd*sector); err != nil {
		return err
	}
	var tables sync.Map
	d.offset = func(i int64) (int64, error) {
		pos := u32(directory[i/512*4:])
		if pos == 0 {
			return 0, nil
		}
		if pos*sector < gd*sector+4*count || pos > data-4 {
			return 0, errDisk
		}
		t, ok := tables.Load(pos)
		if !ok {
			b := make([]byte, 512*4)
			if _, err := d.r.ReadAt(b, pos*sector); err != nil {
				return 0, err
			}
			t, _ = tables.LoadOrStore(pos, b)
		}
		b := u32(t.([]byte)[i%512*4:])
		if b == 0 || b == 1 && h[8]&4 != 0 {
			return 0, nil
		}
		if b < data || b*sector > length-d.grain {
			return 0, errDisk
		}
		return b * sector, nil
	}
	return nil
}
