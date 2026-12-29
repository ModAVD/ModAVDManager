//go:build (!darwin || !cgo) && (!linux || !amd64)

package host

// PhysicalMemory is the memory of this computer in bytes and how much of it is available now.
func PhysicalMemory() (total, available uint64, err error) {
	m, err := GetSystemMemory()
	return m.TotalPhys, m.AvailPhys, err
}
