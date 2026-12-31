// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package vendorfs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"sort"
	"sync"
	"time"
)

var errExt4 = errors.New("invalid or unsupported vendor ext4 filesystem")

const block = 4096

type volume struct {
	ctx                 context.Context
	r                   *io.SectionReader
	blocks, inodes      int64
	perGroup, inodeSize int64
	descriptorSize      int64
	// Looking up every file during a recursive copy must not re-read the
	// directory once per child. Cache only a bounded number of entries.
	mu      sync.Mutex
	dirs    map[int64]directory
	entries int
}

func openExt4(ctx context.Context, r *io.SectionReader) (*volume, error) {
	b := make([]byte, 1024)
	if _, err := r.ReadAt(b, 1024); err != nil {
		return nil, err
	}
	flags := u32(b[96:])
	// FILETYPE, EXTENTS, 64BIT, FLEX_BG and CASEFOLD only. In particular,
	// reject RECOVER and ENCRYPT, even if some directories look readable.
	if u16(b[56:]) != 0xef53 || u16(b[58:]) != 1 || flags&^0x202c2 != 0 || flags&0x42 != 0x42 ||
		u32(b[20:]) != 0 || u32(b[24:]) != 2 || u32(b[0x150:]) != 0 {
		return nil, errExt4
	}
	v := &volume{
		ctx: ctx, r: r, blocks: u32(b[4:]), inodes: u32(b),
		perGroup: u32(b[40:]), inodeSize: u16(b[88:]), descriptorSize: 32,
		dirs: make(map[int64]directory),
	}
	if flags&0x80 != 0 {
		if u16(b[254:]) != 64 {
			return nil, errExt4
		}
		v.descriptorSize = 64
	}
	group := u32(b[32:])
	if v.blocks < 3 || v.blocks > r.Size()/block || group == 0 || group > 8*block ||
		v.inodes < 2 || v.perGroup == 0 || v.perGroup > 8*block || v.inodes > ((v.blocks+group-1)/group)*v.perGroup ||
		(v.inodeSize != 128 && v.inodeSize != 256) {
		return nil, errExt4
	}
	root, err := v.inode(2, ".", fs.ModeDir)
	if err != nil {
		return nil, err
	}
	if _, err := v.directory(root); err != nil {
		return nil, err
	}
	return v, nil
}

type info struct {
	name      string
	num, size int64
	mode      fs.FileMode
	modified  time.Time
	head      []byte
}

func (i *info) Name() string       { return i.name }
func (i *info) Size() int64        { return i.size }
func (i *info) Mode() fs.FileMode  { return i.mode }
func (i *info) ModTime() time.Time { return i.modified }
func (i *info) IsDir() bool        { return i.mode.IsDir() }
func (i *info) Sys() any           { return nil }

func (v *volume) inode(num int64, name string, kind fs.FileMode) (*info, error) {
	if num < 2 || num > v.inodes || kind != fs.ModeDir && kind != 0 {
		return nil, errExt4
	}
	g, i := (num-1)/v.perGroup, (num-1)%v.perGroup
	d := make([]byte, v.descriptorSize)
	descriptor := block + g*v.descriptorSize
	if descriptor > v.blocks*block-v.descriptorSize {
		return nil, errExt4
	}
	if _, err := v.r.ReadAt(d, descriptor); err != nil {
		return nil, err
	}
	table := u32(d[8:])
	if table == 0 || table >= v.blocks || len(d) == 64 && u32(d[40:]) != 0 {
		return nil, errExt4
	}
	off := table*block + i*v.inodeSize
	if off > v.blocks*block-v.inodeSize {
		return nil, errExt4
	}
	b := make([]byte, 128)
	if _, err := v.r.ReadAt(b, off); err != nil {
		return nil, err
	}
	// Check the dirent against the inode. Never interpret a symlink, encrypted,
	// compressed or inline inode as an ordinary extent tree.
	mode, flags := u16(b), u32(b[32:])
	want := int64(0x8000)
	if kind.IsDir() {
		want = 0x4000
	}
	if mode&0xf000 != want ||
		flags&0x80000 == 0 || flags&(0x800|0x10000000|4) != 0 || u16(b[26:]) == 0 || u32(b[20:]) != 0 {
		return nil, errExt4
	}
	size := u32(b[4:]) | u32(b[108:])<<32
	if size < 0 || size > v.blocks*block || kind.IsDir() && (size == 0 || size > 16<<20 || size%block != 0) {
		return nil, errExt4
	}
	return &info{
		name: name, num: num, size: size, mode: kind | fs.FileMode(mode&0777),
		modified: time.Unix(u32(b[16:]), 0), head: b[40:100],
	}, nil
}

type extent struct{ start, end, physical int64 }

// Read the extent tree once per open file, not once per Read. Extent node
// visits and the result are both bounded, including on a cyclic image.
func (v *volume) extents(i *info) ([]extent, error) {
	var runs []extent
	nodes := 0
	var walk func([]byte, int64) error
	walk = func(b []byte, depth int64) error {
		nodes++
		count, capacity := u16(b[2:]), u16(b[4:])
		if nodes > 4096 || u16(b) != 0xf30a || u16(b[6:]) != depth || depth > 5 ||
			capacity == 0 || count > capacity || 12+capacity*12 > int64(len(b)) || (count == 0 && (depth != 0 || nodes > 1)) {
			return errExt4
		}
		for j := int64(0); j < count; j++ {
			e := b[12+j*12:]
			if depth > 0 {
				child := u32(e[4:])
				if child == 0 || child >= v.blocks || u16(e[8:]) != 0 {
					return errExt4
				}
				next := make([]byte, block)
				if _, err := v.r.ReadAt(next, child*block); err != nil {
					return err
				}
				if err := walk(next, depth-1); err != nil {
					return err
				}
				continue
			}
			start, n, physical := u32(e), u16(e[4:]), u32(e[8:])
			unwritten := n > 32768
			if unwritten {
				n -= 32768
			}
			if n == 0 || u16(e[6:]) != 0 || physical == 0 || physical > v.blocks-n ||
				len(runs) >= 1<<18 || len(runs) != 0 && start*block < runs[len(runs)-1].end {
				return errExt4
			}
			if unwritten {
				physical = 0
			}
			runs = append(runs, extent{start * block, (start + n) * block, physical * block})
		}
		return nil
	}
	if err := walk(i.head, u16(i.head[6:])); err != nil {
		return nil, err
	}
	return runs, nil
}

type file struct {
	*info
	v    *volume
	runs []extent
	pos  int64
}

func (v *volume) file(i *info) (*file, error) {
	runs, err := v.extents(i)
	if err != nil {
		return nil, err
	}
	return &file{info: i, v: v, runs: runs}, nil
}

func (f *file) Close() error               { return nil }
func (f *file) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *file) Read(p []byte) (int, error) {
	n, err := f.ReadAt(p, f.pos)
	f.pos += int64(n)
	return n, err
}

func (f *file) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fs.ErrInvalid
	}
	if err := f.v.ctx.Err(); err != nil {
		return 0, err
	}
	j := sort.Search(len(f.runs), func(j int) bool { return f.runs[j].end > off })
	done := 0
	for len(p) > 0 {
		if off >= f.size {
			return done, io.EOF
		}
		n := min(f.size-off, int64(len(p)))
		var loc int64
		if j < len(f.runs) {
			run := f.runs[j]
			if off < run.start {
				n = min(n, run.start-off)
			} else {
				n = min(n, run.end-off)
				if run.physical != 0 {
					loc = run.physical + off - run.start
				}
				j++
			}
		}
		if loc == 0 {
			clear(p[:n])
		} else if got, err := f.v.r.ReadAt(p[:n], loc); err != nil {
			return done + got, err
		}
		p = p[n:]
		off += n
		done += int(n)
	}
	return done, nil
}
