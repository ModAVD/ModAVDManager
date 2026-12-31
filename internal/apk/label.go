// SPDX-License-Identifier: AGPL-3.0-or-later
package apk

import (
	"archive/zip"
	"io"
)

// ReadLabel reads the application label from a base APK. Missing or unsupported
// labels are optional: callers can still display the package name.
func ReadLabel(r io.ReaderAt, size int64, pkg, lang string) string {
	defer func() {
		if v := recover(); v != nil {
			if _, ok := v.(parseError); !ok {
				panic(v)
			}
		}
	}()
	z, err := zip.NewReader(r, size)
	if err != nil || pkg == "" {
		return ""
	}
	xml := labelEntry(z, manifestEntry, 4<<20)
	if xml.u16(0) != resXMLType {
		return ""
	}
	var pool, ids buf
	matched := false
	for node := range xml.children {
		h := node.u16(2)
		switch node.u16(0) {
		case resStringPoolType:
			pool = node
		case resXMLResourceMapType:
			ids = node[h:]
		case resXMLStartElementType:
			tag := pool.text(node.u32(h + 4))
			if !matched {
				typ, value := node.attribute(pool, ids, 0)
				if tag != "manifest" || typ != typeString || pool.text(value) != pkg {
					return ""
				}
				matched = true
				continue
			}
			if tag == "application" {
				typ, value := node.attribute(pool, ids, 0x01010001) // android:label
				switch typ {
				case typeString:
					return pool.text(value)
				case 1: // TYPE_REFERENCE
					return labelEntry(z, "resources.arsc", 32<<20).resourceLabel(value, lang)
				}
				return ""
			}
		}
	}
	return ""
}

// The unqualified package attribute has no Android resource ID.
func (node buf) attribute(pool, ids buf, id uint32) (int, uint32) {
	h := node.u16(2)
	start, step, count := h+node.u16(h+8), node.u16(h+10), node.u16(h+12)
	if step < 20 || count > 1024 {
		return 0, 0
	}
	for k := 0; k < count; k++ {
		a := start + k*step
		name := node.u32(a + 4)
		if id == 0 {
			if pool.text(name) != "package" {
				continue
			}
		} else if name >= uint32(len(ids)/4) || ids.u32(int(name)*4) != id {
			continue
		}
		return node.u8(a + 15), node.u32(a + 16)
	}
	return 0, 0
}

func labelEntry(z *zip.Reader, name string, limit uint64) buf {
	var file *zip.File
	for _, f := range z.File {
		if f.Name == name {
			if file != nil || f.UncompressedSize64 > limit || f.CompressedSize64 > limit {
				return nil
			}
			file = f
		}
	}
	if file == nil || file.UncompressedSize64 == 0 {
		return nil
	}
	r, err := file.Open()
	if err != nil {
		return nil
	}
	defer r.Close()
	b := make([]byte, file.UncompressedSize64)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil
	}
	// Read through EOF so archive/zip checks the CRC and the reported size.
	var extra [1]byte
	if _, err := r.Read(extra[:]); err != io.EOF {
		return nil
	}
	return b
}

// Binary XML and resource tables use the same ResChunk_header framing.
func (b buf) children(yield func(buf) bool) {
	for pos, end := b.u16(2), b.at(0, b.u32(4)); pos < end; {
		n := b.at(pos, b.u32(pos+4))
		h := b.u16(pos + 2)
		if h < 8 || n < pos+h || n > end {
			fail("invalid Android resource chunk size")
		}
		if !yield(b[pos:n]) {
			return
		}
		pos = n
	}
}

// Decode only the referenced strings, bounded even for a malformed UTF-16 length.
func (b buf) text(index uint32) string {
	if index >= b.u32(8) || index >= uint32(len(b)/4) {
		fail("invalid Android string index")
	}
	start := b.at(0, b.u32(20))
	off := b.at(start, b.u32(b.u16(2)+4*int(index)))
	return b[:min(len(b), off+8192)].poolText(off, b.u32(16)&utf8Flag != 0, index)
}

func (b buf) resourceLabel(id uint32, lang string) string {
	if b.u16(0) != 2 {
		return ""
	}
	var pool buf
	var best int
	var index uint32
	for pack := range b.children {
		if pack.u16(0) == resStringPoolType {
			pool = pack
			continue
		}
		if pack.u16(0) != 0x0200 || pack.u32(8) != id>>24 {
			continue
		}
		for typ := range pack.children {
			if typ.u16(0) != 0x0201 || typ.u8(8) != int(id>>16&255) {
				continue
			}
			score := 1
			if language := string(typ.span(28, 2)); language != "\x00\x00" {
				if language != lang {
					continue
				}
				score = 2
				if region := string(typ.span(30, 2)); region == "\x00\x00" || region == "CN" || region == "US" {
					score = 3
				}
			}
			if score > best {
				if i, ok := typ.stringEntry(int(id & 0xffff)); ok {
					best, index = score, i
				}
			}
		}
	}
	if best == 0 {
		return ""
	}
	return pool.text(index)
}

// AAPT2 can store entry offsets as byte offsets, 16-bit units of four bytes or sparse pairs.
func (b buf) stringEntry(key int) (uint32, bool) {
	h, flags, count := b.u16(2), b.u8(9), b.u32(12)
	if count > 65536 {
		return 0, false
	}
	var offset uint32
	switch {
	case flags&1 != 0:
		i := 0
		for i < int(count) && b.u16(h+4*i) < key {
			i++
		}
		if i == int(count) || b.u16(h+4*i) != key {
			return 0, false
		}
		offset = 4 * uint32(b.u16(h+4*i+2))
	case uint32(key) >= count:
		return 0, false
	case flags&2 != 0:
		n := b.u16(h + 2*key)
		if n == 0xffff {
			return 0, false
		}
		offset = 4 * uint32(n)
	default:
		offset = b.u32(h + 4*key)
		if offset == 0xffffffff {
			return 0, false
		}
	}
	at := b.at(b.at(0, b.u32(16)), offset)
	entryFlags := b.u16(at + 2)
	if entryFlags&1 != 0 {
		return 0, false
	}
	if entryFlags&8 != 0 {
		return b.u32(at + 4), entryFlags>>8 == typeString
	}
	value := at + b.u16(at)
	return b.u32(value + 4), b.u8(value+3) == typeString
}
