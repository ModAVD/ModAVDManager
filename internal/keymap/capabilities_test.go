package keymap

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/windowrec"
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

const manifestV1 = `{"protocol":1,"guestKeys":["ESCAPE"],"execute":["guestKey.v1"],"edit":[]}`
const extendedManifestV1 = `{"editKeys":[],"next":{"options":[1,null]},"protocol":1,"guestKeys":["ESCAPE"],"execute":["guestKey.v1"],"edit":[]}`

func TestPECapabilityManifest(t *testing.T) {
	for _, tt := range []struct {
		name, section, data string
		ok                  bool
	}{
		{"execute independently of edit", ".mdkey", manifestV1 + "\x00", true},
		{"additional fields", ".mdkey", extendedManifestV1 + "\x00", true},
		{"nested claims", ".mdkey", `{"protocol":1,"execute":[],"edit":[],"next":` + manifestV1 + "}\x00", false},
		{"extra JSON", ".mdkey", manifestV1 + "{}\x00", false},
		{"null key", ".mdkey", `{"protocol":1,"guestKeys":[null,"ESCAPE"],"execute":["guestKey.v1"],"edit":[]}` + "\x00", false},
		{"unrelated string", ".rdata", manifestV1 + "\x00", false},
		{"no terminator", ".mdkey", manifestV1, false},
		{"past terminator", ".mdkey", manifestV1 + "\x00extra\x00", false},
		{"wrong protocol", ".mdkey", `{"protocol":2,"guestKeys":["ESCAPE"],"execute":["guestKey.v1"],"edit":[]}` + "\x00", false},
		{"no protocol", ".mdkey", `{"guestKeys":["ESCAPE"],"execute":["guestKey.v1"],"edit":[]}` + "\x00", false},
		{"no table", ".mdkey", `{"protocol":1,"execute":["guestKey.v1"],"edit":[]}` + "\x00", false},
		{"empty table", ".mdkey", `{"protocol":1,"guestKeys":[],"execute":["guestKey.v1"],"edit":[]}` + "\x00", false},
		{"another key", ".mdkey", `{"protocol":1,"guestKeys":["BACK"],"execute":["guestKey.v1"],"edit":[]}` + "\x00", false},
		{"key case", ".mdkey", `{"protocol":1,"guestKeys":["Escape"],"execute":["guestKey.v1"],"edit":[]}` + "\x00", false},
		{"field case", ".mdkey", `{"protocol":1,"guestkeys":["ESCAPE"],"execute":["guestKey.v1"],"edit":[]}` + "\x00", false},
		{"feature case", ".mdkey", `{"protocol":1,"guestKeys":["ESCAPE"],"execute":["guestkey.v1"],"edit":[]}` + "\x00", false},
		{"invalid key type", ".mdkey", `{"protocol":1,"guestKeys":[111,"ESCAPE"],"execute":["guestKey.v1"],"edit":[]}` + "\x00", false},
		{"missing editor list", ".mdkey", `{"protocol":1,"guestKeys":["ESCAPE"],"execute":["guestKey.v1"]}` + "\x00", false},
		{"duplicate member", ".mdkey", `{"protocol":2,"protocol":1,"guestKeys":["ESCAPE"],"execute":["guestKey.v1"],"edit":[]}` + "\x00", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := readPECapabilities(bytes.NewReader(capabilityImage(t, tt.section, tt.data))).result("offline")
			if c.Protocol != 1 || c.GuestKeys == nil || c.CanExecuteGuestKey(guestKeyEscape) != tt.ok || c.CanEditGuestKey(guestKeyEscape) {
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
		{"new window field", "next", map[string]any{"pid": 123, "editKeys": []string{}}, true},
		{"ambiguous PID", "PID", 42, false},
		{"another PID", "pid", 43, false}, {"other instance", "instance", 1, false},
		{"missing instance zero", "instance", nil, false}, {"other document", "document", doc + ".old", false},
		{"protocol", "protocol", 2, false}, {"relative path", "document", filepath.Base(doc), false},
		{"missing protocol", "protocol", nil, false},
		{"missing table", "guestKeys", nil, false}, {"empty table", "guestKeys", []string{}, false},
		{"wrong key", "guestKeys", []string{"BACK"}, false}, {"key case", "guestKeys", []string{"escape"}, false},
		{"malformed table", "guestKeys", "ESCAPE", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			report := map[string]any{"protocol": 1, "pid": 42, "creationTime": "134000000000000001", "instance": 0, "document": doc, "execute": []string{guestKeyV1}, "edit": []string{guestKeyV1}, "guestKeys": []string{guestKeyEscape}}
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
			if c.Source != "live" || c.Protocol != 1 || c.GuestKeys == nil || c.CanExecuteGuestKey(guestKeyEscape) != tt.ok || c.CanEditGuestKey(guestKeyEscape) != tt.ok {
				t.Fatalf("capabilities = %+v", c)
			}
		})
	}
}

func TestNextEngineCapabilitiesReason(t *testing.T) {
	r := keymapRoot(t)
	for _, tt := range []struct {
		name, source, want string
	}{
		{"headless qemu", "unknown", "unknown"},
		{"window without a report", "live", "unknown"},
		{"offline", "offline", "offline"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := capabilitiesForProcess(r, 1, engine.Next, host.Process{PID: 10, Name: "fishtank.exe", Created: 10}, tt.source, keymapSnapshot{})
			if c.Source != tt.want || c.Reason != nextWindowKeymapUnverified ||
				len(c.Execute) != 0 || len(c.Edit) != 0 || len(c.GuestKeys) != 0 {
				t.Fatalf("capabilities = %+v", c)
			}
		})
	}
	if c := capabilitiesForProcess(r, 1, engine.Classic, host.Process{}, "offline", keymapSnapshot{}); c.Reason != "" {
		t.Fatalf("classic capabilities gained a reason: %+v", c)
	}
}

func TestLiveWindowProtocolRechecksIdentity(t *testing.T) {
	window := host.Process{PID: 10, Name: windowrec.ProgramName, Created: 12}
	classic := host.Process{PID: 11, Name: root.CurrentPlatform().QEMU, Created: 13}
	reused := window
	reused.Created++
	for _, tc := range []struct {
		name              string
		kind              engine.Kind
		process, current  host.Process
		hwnd, found, want bool
	}{
		{"next", engine.Next, window, window, true, true, true},
		{"classic", engine.Classic, classic, classic, true, true, true},
		{"not a Next window", engine.Next, classic, classic, true, true, false},
		{"not a classic window", engine.Classic, window, window, true, true, false},
		{"missing HWND property", engine.Next, window, window, false, true, false},
		{"gone after HWND read", engine.Next, window, window, true, false, false},
		{"reused after HWND read", engine.Next, window, reused, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := keymapSnapshot{
				windowProtocol: func(pid, epoch uint32) bool { return tc.hwnd && pid == tc.process.PID && epoch == 0 },
				findProcess:    func(pid uint32) (host.Process, bool) { return tc.current, tc.found && pid == tc.process.PID },
			}
			if got := liveWindowSupportsProtocol(tc.kind, tc.process, s, 0); got != tc.want {
				t.Fatalf("protocol verified = %t, want %t", got, tc.want)
			}
		})
	}
}
