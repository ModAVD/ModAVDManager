// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package vendorfs

import (
	"io"
	"io/fs"
	"strings"
)

type entry struct {
	v    *volume
	num  int64
	name string
	kind fs.FileMode
}

func (e entry) Name() string      { return e.name }
func (e entry) Type() fs.FileMode { return e.kind }
func (e entry) IsDir() bool       { return e.kind.IsDir() }
func (e entry) Info() (fs.FileInfo, error) {
	in, err := e.v.inode(e.num, e.name, e.kind)
	if err != nil {
		return nil, err
	}
	return in, nil
}

type directory map[string]entry

func (v *volume) directory(in *info) (directory, error) {
	if !in.IsDir() {
		return nil, fs.ErrInvalid
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if dir := v.dirs[in.num]; dir != nil {
		return dir, nil
	}
	f, err := v.file(in)
	if err != nil {
		return nil, err
	}
	dir := make(directory)
	var buf [block]byte
	for f.pos < in.size {
		if _, err := f.Read(buf[:]); err != nil {
			return nil, err
		}
		for p := buf[:]; len(p) > 0; {
			if len(p) < 8 {
				return nil, errExt4
			}
			num, rec, n := u32(p), u16(p[4:]), int64(p[6])
			if rec < 8+n || rec%4 != 0 || rec > int64(len(p)) {
				return nil, errExt4
			}
			name, t := string(p[8:8+n]), p[7]
			p = p[rec:]
			if num == 0 || name == "." || name == ".." {
				continue
			}
			if num < 2 || num > v.inodes || !fs.ValidPath(name) || strings.ContainsAny(name, "/\\\x00") || len(dir) >= 1<<17 {
				return nil, errExt4
			}
			if _, found := dir[name]; found {
				return nil, errExt4
			}
			var kind fs.FileMode
			switch t {
			case 1:
			case 2:
				kind = fs.ModeDir
			case 7:
				kind = fs.ModeSymlink
			case 0:
				return nil, errExt4
			default:
				kind = fs.ModeIrregular
			}
			dir[name] = entry{v, num, name, kind}
		}
	}
	if v.entries+len(dir)+1 > 1<<17 {
		clear(v.dirs)
		v.entries = 0
	}
	v.dirs[in.num] = dir
	v.entries += len(dir) + 1
	return dir, nil
}

func (v *volume) lookup(name string) (*info, error) {
	if !fs.ValidPath(name) || len(name) > 4096 {
		return nil, fs.ErrInvalid
	}
	in, err := v.inode(2, ".", fs.ModeDir)
	if err != nil || name == "." {
		return in, err
	}
	seen := map[int64]bool{2: true}
	for part := range strings.SplitSeq(name, "/") {
		dir, err := v.directory(in)
		if err != nil {
			return nil, err
		}
		e, ok := dir[part]
		if !ok {
			// Android can match a differently cased package directory on
			// casefold volumes. Let Android resolve it rather than omit its files.
			for actual := range dir {
				if strings.EqualFold(part, actual) {
					return nil, errExt4
				}
			}
			return nil, fs.ErrNotExist
		}
		if seen[e.num] {
			return nil, errExt4
		}
		seen[e.num] = true
		in, err = v.inode(e.num, e.name, e.kind)
		if err != nil {
			return nil, err
		}
	}
	return in, nil
}

func (v *volume) Open(name string) (fs.File, error) {
	in, err := v.lookup(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	if in.IsDir() {
		return &folder{info: in, v: v}, nil
	}
	f, err := v.file(in)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return f, nil
}

type folder struct {
	*info
	v        *volume
	children []fs.DirEntry
}

func (d *folder) Close() error               { return nil }
func (d *folder) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *folder) Read([]byte) (int, error)   { return 0, fs.ErrInvalid }
func (d *folder) ReadDir(n int) ([]fs.DirEntry, error) {
	if err := d.v.ctx.Err(); err != nil {
		return nil, err
	}
	if d.children == nil {
		dir, err := d.v.directory(d.info)
		if err != nil {
			return nil, err
		}
		d.children = make([]fs.DirEntry, 0, len(dir))
		for _, e := range dir {
			d.children = append(d.children, e)
		}
	}
	if n > 0 && len(d.children) == 0 {
		return nil, io.EOF
	}
	if n <= 0 || n > len(d.children) {
		n = len(d.children)
	}
	out := d.children[:n:n]
	d.children = d.children[n:]
	return out, nil
}
