package keymap

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/host"
)

func capabilityImage(t *testing.T, name, manifest string) []byte {
	t.Helper()
	var image bytes.Buffer
	dos := make([]byte, 128)
	copy(dos, "MZ")
	binary.LittleEndian.PutUint32(dos[60:], 128)
	image.Write(dos)
	image.WriteString("PE\x00\x00")
	write := func(v any) {
		t.Helper()
		if err := binary.Write(&image, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	opt := pe.OptionalHeader64{Magic: 0x20b, SectionAlignment: 4096, FileAlignment: 512, SizeOfHeaders: 512, SizeOfImage: 8192, NumberOfRvaAndSizes: 16}
	write(pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, NumberOfSections: 1, SizeOfOptionalHeader: uint16(binary.Size(opt)), Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE})
	write(opt)
	s := pe.SectionHeader32{VirtualAddress: 4096, VirtualSize: uint32(len(manifest)), PointerToRawData: 512, SizeOfRawData: 512, Characteristics: 0x40000040}
	copy(s.Name[:], name)
	write(s)
	image.Write(make([]byte, 512-image.Len()))
	image.WriteString(manifest)
	image.Write(make([]byte, 512-len(manifest)))
	return image.Bytes()
}

const manifestV1 = `{"protocol":1,"execute":["guestKey.escape.v1"],"edit":[]}`

func TestPECapabilityManifest(t *testing.T) {
	for _, tt := range []struct {
		name, section, data string
		ok                  bool
	}{
		{"execute independently of edit", ".mdkey", manifestV1 + "\x00", true},
		{"unrelated string", ".rdata", manifestV1 + "\x00", false},
		{"no terminator", ".mdkey", manifestV1, false},
		{"past terminator", ".mdkey", manifestV1 + "\x00extra\x00", false},
		{"wrong protocol", ".mdkey", `{"protocol":2,"execute":["guestKey.escape.v1"],"edit":[]}` + "\x00", false},
		{"missing editor list", ".mdkey", `{"protocol":1,"execute":["guestKey.escape.v1"]}` + "\x00", false},
		{"duplicate member", ".mdkey", `{"protocol":2,"protocol":1,"execute":["guestKey.escape.v1"],"edit":[]}` + "\x00", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := readPECapabilities(bytes.NewReader(capabilityImage(t, tt.section, tt.data))).result("offline")
			if c.SupportsExecute(GuestKeyEscape) != tt.ok || c.SupportsEdit(GuestKeyEscape) {
				t.Fatalf("capabilities = %+v", c)
			}
		})
	}
}

func TestCapabilityReportIdentity(t *testing.T) {
	doc := filepath.Join(t.TempDir(), "modavd-keymap.json")
	process := host.Process{PID: 42, Created: 134000000000000001}
	for _, tt := range []struct {
		name, field string
		value       any
		ok          bool
	}{
		{"current", "", "", true}, {"PID reuse", "creationTime", "134000000000000000", false},
		{"another PID", "pid", 43, false}, {"other instance", "instance", 1, false},
		{"missing instance zero", "instance", nil, false}, {"other document", "document", doc + ".old", false},
		{"protocol", "protocol", 2, false}, {"relative path", "document", filepath.Base(doc), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			report := map[string]any{"protocol": 1, "pid": 42, "creationTime": "134000000000000001", "instance": 0, "document": doc, "execute": []string{GuestKeyEscape}, "edit": []string{GuestKeyEscape}}
			if tt.field != "" {
				report[tt.field] = tt.value
			}
			if tt.value == nil {
				delete(report, tt.field)
			}
			data, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(doc+".capabilities.json", data, 0600); err != nil {
				t.Fatal(err)
			}
			c := liveCapabilities(doc, 0, process)
			if c.Source != "live" || c.SupportsExecute(GuestKeyEscape) != tt.ok || c.SupportsEdit(GuestKeyEscape) != tt.ok {
				t.Fatalf("capabilities = %+v", c)
			}
		})
	}
}
