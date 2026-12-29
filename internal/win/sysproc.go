//go:build windows

package win

import (
	"encoding/binary"
	"errors"
	"unicode/utf16"
	"unsafe"
)

// systemProcessInformation is SYSTEM_INFORMATION_CLASS SystemProcessInformation.
const systemProcessInformation = 5

// ProcessCounters is one entry of SystemProcesses (host.ProcessCounters has the same fields).
type ProcessCounters struct {
	PID        uint32
	Name       string
	Created    uint64
	CPUTime    uint64
	PageFaults uint64
	HardFaults uint64
	WorkingSet uint64
	Commit     uint64
}

// SYSTEM_PROCESS_INFORMATION on 64-bit Windows (phnt's layout; HardFaultCount since Windows 7). Offsets in bytes.
const (
	spiNextEntry      = 0
	spiHardFaults     = 16
	spiCreateTime     = 32
	spiUserTime       = 40
	spiKernelTime     = 48
	spiNameLength     = 56 // UNICODE_STRING.Length, in bytes
	spiNameBuffer     = 64 // UNICODE_STRING.Buffer
	spiPID            = 80
	spiParentPID      = 88
	spiPageFaults     = 128
	spiWorkingSet     = 144
	spiPagefileUsage  = 184 // the private commit charge (PROCESS_MEMORY_COUNTERS_EX.PrivateUsage)
	spiMinEntryLength = 216
)

var errProcessTable = errors.New("进程表的格式认不出")

// SystemProcesses reads every process's name and counters in one NtQuerySystemInformation call: the same numbers
// GetProcessMemoryInfo gives, plus the hard faults, without opening any process.
func SystemProcesses() ([]ProcessCounters, error) {
	var buf processBuffer
	b, err := buf.read()
	if err != nil {
		return nil, err
	}
	return parseSystemProcesses(b, uint64(uintptr(unsafe.Pointer(&b[0]))))
}

// Keep the kernel buffer 8-byte aligned. The result aliases it until the next read.
type processBuffer []uint64

func (scratch *processBuffer) read() ([]byte, error) {
	if err := procNtQuerySystemInformation.Find(); err != nil {
		return nil, err
	}
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return nil, errProcessTable // the offsets above are the 64-bit layout
	}
	buf := *scratch
	size := max(1<<20, uint32(len(buf)*8))
	for range 6 {
		if len(buf) < int(size/8) {
			buf = make([]uint64, size/8)
		}
		var ret uint32
		st, _, _ := procNtQuerySystemInformation.Call(systemProcessInformation, uintptr(unsafe.Pointer(&buf[0])),
			uintptr(size), uintptr(unsafe.Pointer(&ret)))
		switch uint32(st) {
		case 0:
			if ret == 0 || ret > size {
				return nil, errProcessTable
			}
			*scratch = buf
			return unsafe.Slice((*byte)(unsafe.Pointer(&buf[0])), ret), nil
		case statusInfoLengthMismatch, statusBufferOverflow, statusBufferTooSmall:
			// processes come and go between the calls: ask for some more than it said
			size = (max(ret+ret/4, size*2) + 7) &^ 7
		default:
			return nil, ntError(st)
		}
	}
	return nil, errProcessTable
}

func parseSystemProcesses(b []byte, base uint64) ([]ProcessCounters, error) {
	le := binary.LittleEndian
	var out []ProcessCounters
	err := walkProcessTable(b, base, func(e []byte, name string) {
		p := ProcessCounters{
			Name:       name,
			PID:        uint32(le.Uint64(e[spiPID:])),
			Created:    le.Uint64(e[spiCreateTime:]),
			CPUTime:    le.Uint64(e[spiUserTime:]) + le.Uint64(e[spiKernelTime:]),
			HardFaults: uint64(le.Uint32(e[spiHardFaults:])),
			PageFaults: uint64(le.Uint32(e[spiPageFaults:])),
			WorkingSet: le.Uint64(e[spiWorkingSet:]),
			Commit:     le.Uint64(e[spiPagefileUsage:]),
		}
		out = append(out, p)
	})
	return out, err
}

// parseProcessCandidates must reject an incomplete snapshot: a missing
// candidate could otherwise look like a stopped instance.
func parseProcessCandidates(b []byte, base uint64) ([]Process, error) {
	out := make([]Process, 0, 512)
	err := walkProcessTable(b, base, func(e []byte, name string) {
		pid := binary.LittleEndian.Uint32(e[spiPID:])
		if pid == 0 && name == "" { // Toolhelp's idle entry
			name = "[System Process]"
		}
		out = append(out, Process{PID: pid, PPID: binary.LittleEndian.Uint32(e[spiParentPID:]), Name: name})
	})
	if err != nil {
		return nil, err
	}
	for _, p := range out {
		if p.Name == "" {
			return nil, errProcessTable
		}
	}
	return out, nil
}

// Image names point into the kernel output. Read only within the returned bytes.
func walkProcessTable(b []byte, base uint64, visit func([]byte, string)) error {
	le := binary.LittleEndian
	var local [260]uint16
	for off := 0; ; {
		if off+spiMinEntryLength > len(b) {
			return errProcessTable
		}
		e := b[off:]
		var name string
		n, ptr := uint64(le.Uint16(e[spiNameLength:])), le.Uint64(e[spiNameBuffer:])
		if n > 0 && n%2 == 0 && ptr >= base && n <= uint64(len(b)) && ptr-base <= uint64(len(b))-n {
			s := b[ptr-base : ptr-base+n]
			u := local[:]
			if int(n/2) > len(u) {
				u = make([]uint16, n/2)
			}
			u = u[:n/2]
			for k := range u {
				u[k] = le.Uint16(s[2*k:])
			}
			name = string(utf16.Decode(u))
		}
		visit(e, name)
		next := int(le.Uint32(e[spiNextEntry:]))
		if next == 0 {
			return nil
		}
		if next < spiMinEntryLength || next > len(e) {
			return errProcessTable
		}
		off += next
	}
}
