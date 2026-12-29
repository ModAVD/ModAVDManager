//go:build linux && amd64

package host

import (
	"os"

	"modavd/internal/linux"
)

// PhysicalMemory is the memory of this computer in bytes and how much of it is available now.
func PhysicalMemory() (total, available uint64, err error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, err
	}
	return linux.ParseMemInfo(string(b))
}
