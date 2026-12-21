package hostlaunch

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
)

const (
	// CSTFileName is the table in the instance's folder.
	CSTFileName  = "modavd-cst.aml"
	CSTLatencyUS = 100
	// QEMU names its processor objects C000 through C0FE.
	CSTMaxCPUs = 255
)

// WriteCSTTable puts the table for cpus processors into instDir and returns its path relative to emuDir, the
// emulator's working directory. Relative because QEMU splits file= at ':' and ',' and opens the name with the ANSI
// code page: <root>\sdk\emulator -> ..\..\avd\mas_<i>.avd\modavd-cst.aml is plain ASCII wherever the root is.
func WriteCSTTable(emuDir, instDir string, cpus int) (string, error) {
	path := filepath.Join(instDir, CSTFileName)
	rel, err := filepath.Rel(emuDir, path)
	if err != nil {
		return "", fmt.Errorf("%s 和模拟器目录 %s 不在同一个盘上", path, emuDir)
	}
	for _, c := range rel {
		if c >= 0x80 || c < 0x20 || c == ':' || c == ',' || c == '"' {
			return "", fmt.Errorf("表的相对路径 %s 里有 QEMU 命令行放不下的字符", rel)
		}
	}
	table := CSTTable(cpus, CSTLatencyUS)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, table) {
		return rel, nil
	}
	if err := os.WriteFile(path, table, 0o644); err != nil {
		return "", err
	}
	return rel, nil
}

// CSTTable is an ACPI SSDT that adds to each of QEMU's processor objects \_SB.CPUS.C000 .. (one per CPU)
//
//	Name (_CST, Package () { 1, Package () { ResourceTemplate () { Register (FFixedHW, 0, 0, 0) }, 1, latency, 1000 } })
//
// i.e. one C-state of type C1. Bit offset 0 is not the MWAIT encoding, so Linux enters it with HLT ("ACPI HLT").
// A table naming a processor QEMU did not create fails to load in the guest and changes nothing.
func CSTTable(cpus, latencyUs int) []byte {
	// Generic Register Descriptor (0x82, 12 bytes: FFixedHW, width 0, offset 0, access 0, address 0) + End Tag
	res := append([]byte{0x82, 0x0c, 0x00, 0x7f, 0x00, 0x00, 0x00}, make([]byte, 8)...)
	res = append(res, 0x79, 0x00)
	buffer := amlPackage(0x11, append(amlInteger(len(res)), res...))
	state := []byte{0x04}
	state = append(state, buffer...)
	state = append(state, amlInteger(1)...)         // type C1
	state = append(state, amlInteger(latencyUs)...) // worst-case exit latency, microseconds
	state = append(state, amlInteger(1000)...)      // power, milliwatts (unused by Linux)
	cst := append([]byte{0x02}, amlInteger(1)...)   // two elements: the count, then the one state
	cst = append(cst, amlPackage(0x12, state)...)
	term := append([]byte{0x08, '_', 'C', 'S', 'T'}, amlPackage(0x12, cst)...)

	var body []byte
	for i := 0; i < cpus; i++ {
		name := fmt.Sprintf("\\/\x03_SB_CPUSC%03X", i) // root, MultiNamePrefix, 3 segments
		body = append(body, amlPackage(0x10, append([]byte(name), term...))...)
	}
	table := make([]byte, 36, 36+len(body))
	copy(table[0:], "SSDT")
	binary.LittleEndian.PutUint32(table[4:], uint32(36+len(body)))
	table[8] = 1 // revision
	copy(table[10:], "MODAVD")
	copy(table[16:], "CPUCST  ")
	binary.LittleEndian.PutUint32(table[24:], 1)
	copy(table[28:], "MAVD")
	binary.LittleEndian.PutUint32(table[32:], 1)
	table = append(table, body...)
	var sum byte
	for _, b := range table {
		sum += b
	}
	table[9] = -sum
	return table
}

// amlPackage is op, PkgLength, content. PkgLength counts its own bytes: one byte up to 63, else the low nibble in the
// lead byte (with the number of following bytes in its top two bits) and the rest in up to three more.
func amlPackage(op byte, content []byte) []byte {
	out := []byte{op}
	for n := 1; n <= 4; n++ {
		total := len(content) + n
		if n == 1 {
			if total <= 0x3f {
				out = append(out, byte(total))
				break
			}
			continue
		}
		if total < 1<<(4+8*(n-1)) {
			out = append(out, byte(n-1)<<6|byte(total&0x0f))
			for k, rest := 1, total>>4; k < n; k, rest = k+1, rest>>8 {
				out = append(out, byte(rest))
			}
			break
		}
	}
	return append(out, content...)
}

// amlInteger is the shortest AML integer constant for v (0 <= v < 2^32).
func amlInteger(v int) []byte {
	switch {
	case v == 0:
		return []byte{0x00}
	case v == 1:
		return []byte{0x01}
	case v <= 0xff:
		return []byte{0x0a, byte(v)}
	case v <= 0xffff:
		return []byte{0x0b, byte(v), byte(v >> 8)}
	default:
		return []byte{0x0c, byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}
	}
}
