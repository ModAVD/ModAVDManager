package host

// GPUMemory is one graphics adapter's memory in bytes. Dedicated is for the adapter alone; on an integrated GPU it is
// the part of system memory the firmware set aside. Shared is the most it may borrow from system memory. The Used
// values cover all programs and are nil when Windows has no reading.
type GPUMemory struct {
	Name                      string
	Dedicated, Shared         uint64
	DedicatedUsed, SharedUsed *uint64
}
