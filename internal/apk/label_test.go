package apk

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

func TestReadLabel(t *testing.T) {
	const pkg = "com.example.game"
	manifest := func(label attr) []byte {
		d := standard(true, pkg)
		d.strs = append(d.strs, "application", "label", "Pocket")
		d.ids = append(d.ids, make([]uint32, 7)...)
		d.ids = append(d.ids, 0x01010001)
		root := d.bytes()
		d.tag, d.attrs = 8, []attr{label}
		app := d.bytes()
		// Place the application element before the manifest's closing tag.
		body := append(bytes.Clone(root[8:len(root)-24]), app[len(app)-80:]...)
		return chunk(resXMLType, 8, nil, append(body, root[len(root)-24:]...))
	}
	resource := func(lang string, index uint32) []byte {
		h := make([]byte, 40)
		h[0] = 1
		binary.LittleEndian.PutUint32(h[4:], 1)
		binary.LittleEndian.PutUint32(h[8:], 52)
		binary.LittleEndian.PutUint32(h[12:], 28)
		copy(h[20:], lang)
		value := le32([]byte{8, 0, 0, typeString}, index)
		return chunk(0x201, 48, h, append(le32(le32(le32(nil, 0), 8), 0), value...))
	}
	header := make([]byte, 280)
	header[0] = 0x7f
	pack := chunk(0x200, 288, header, append(resource("", 0), resource("zh", 1)...))
	pool := stringPoolChunk([]string{"Default", "口袋"}, false)
	table := chunk(2, 12, le32(nil, 1), append(pool, pack...))
	literal := manifest(attr{9, noIndex, typeString, 10})
	ref := manifest(attr{9, noIndex, 1, 0x7f010000})
	for _, tc := range []struct {
		name            string
		xml, table      []byte
		pkg, lang, want string
	}{
		{"literal", literal, nil, pkg, "zh", "Pocket"},
		{"localized", ref, table, pkg, "zh", "口袋"},
		{"default", ref, table, pkg, "en", "Default"},
		{"wrong package", ref, table, "com.example.other", "zh", ""},
		{"bad resource", ref, table[:20], pkg, "zh", ""},
		{"bad manifest", literal[:17], nil, pkg, "en", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeZip(t, entry{name: manifestEntry, data: tc.xml}, entry{name: "resources.arsc", data: tc.table, store: true})
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := ReadLabel(bytes.NewReader(data), int64(len(data)), tc.pkg, tc.lang); got != tc.want {
				t.Fatalf("label=%q, want %q", got, tc.want)
			}
		})
	}
}
