// SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"strconv"
)

// Both PackageManager files exist as text XML on older images and as Android
// binary XML on newer ones. Read only direct children of the expected root.
var errSettings = errors.New("unsupported Android package settings")

type attributes map[string]string

func readSettings(disk fs.FS, name, root, item string, visit func(attributes) error) error {
	f, err := disk.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errSettings
	}
	if bytes.HasPrefix(data, []byte("ABX\x00")) {
		r := abxReader{data: data[4:]}
		return r.scan(root, item, visit)
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	depth := 0
	found := false
	for {
		token, err := d.Token()
		if err == io.EOF && found && depth == 0 {
			return nil
		}
		if err != nil {
			return errSettings
		}
		switch tag := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if found || tag.Name.Local != root {
					return errSettings
				}
				found = true
			}
			depth++
			if depth > 128 {
				return errSettings
			}
			if depth == 2 && tag.Name.Local == item {
				a := attributes{}
				for _, attr := range tag.Attr {
					a[attr.Name.Local] = attr.Value
				}
				if err := visit(a); err != nil {
					return err
				}
			}
		case xml.EndElement:
			depth--
		}
	}
}

// ABX v0 uses a shared, document-local table of interned tag names,
// attribute names and values. Even unselected tags can define later names.
type abxReader struct {
	data []byte
	pool []string
	err  error
}

func (r *abxReader) take(n int) []byte {
	if n > len(r.data) {
		r.err = errSettings
		return nil
	}
	v := r.data[:n]
	r.data = r.data[n:]
	return v
}
func (r *abxReader) length() int {
	b := r.take(2)
	if b == nil {
		return 0
	}
	return int(binary.BigEndian.Uint16(b))
}
func (r *abxReader) str(intern bool) string {
	if intern {
		i := r.length()
		if i != 65535 {
			if i >= len(r.pool) {
				r.err = errSettings
				return ""
			}
			return r.pool[i]
		}
	}
	v := string(r.take(r.length()))
	if intern && len(r.pool) < 65535 {
		r.pool = append(r.pool, v)
	}
	return v
}
func (r *abxReader) value(t byte) string {
	switch t {
	case 1:
	case 2, 3:
		return r.str(t == 3)
	case 4, 5:
		r.take(r.length())
	case 6, 7:
		if b := r.take(4); b != nil {
			return strconv.FormatUint(uint64(binary.BigEndian.Uint32(b)), 10)
		}
	case 10:
		r.take(4)
	case 8, 9, 11:
		r.take(8)
	case 12:
		return "true"
	case 13:
		return "false"
	default:
		r.err = errSettings
	}
	return ""
}
func (r *abxReader) scan(root, item string, visit func(attributes) error) error {
	if !bytes.Equal(r.take(1), []byte{0x10}) {
		return errSettings
	}
	var stack []string
	found := false
	for len(r.data) > 0 && r.err == nil {
		tok := r.take(1)[0]
		switch tok {
		case 0x11:
			if found && len(stack) == 0 && len(r.data) == 0 {
				return nil
			}
			return errSettings
		case 0x32:
			name := r.str(true)
			if len(stack) == 0 {
				if found || name != root {
					return errSettings
				}
				found = true
			}
			if len(stack) >= 128 {
				return errSettings
			}
			stack = append(stack, name)
			var a attributes
			if len(stack) == 2 && name == item {
				a = attributes{}
			}
			for len(r.data) > 0 && r.data[0]&15 == 15 && r.err == nil {
				t := r.take(1)[0] >> 4
				k := r.str(true)
				v := r.value(t)
				if a != nil {
					a[k] = v
				}
			}
			if a != nil && r.err == nil {
				if err := visit(a); err != nil {
					return err
				}
			}
		case 0x33:
			if len(stack) == 0 || stack[len(stack)-1] != r.str(true) {
				return errSettings
			}
			stack = stack[:len(stack)-1]
		default:
			if tok&15 < 4 || tok&15 > 10 {
				return errSettings
			}
			r.value(tok >> 4)
		}
	}
	return errSettings
}
