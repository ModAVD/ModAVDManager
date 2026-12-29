//go:build darwin && cgo

package host

import "modavd/internal/macos"

// PhysicalMemory is the memory of this computer in bytes and how much of it is available now.
func PhysicalMemory() (total, available uint64, err error) {
	total, err = macos.SystemNumber("hw.memsize")
	if err != nil {
		return 0, 0, err
	}
	mb, err := macos.AvailableMemoryMB()
	if err != nil {
		return 0, 0, err
	}
	return total, mb << 20, nil
}
