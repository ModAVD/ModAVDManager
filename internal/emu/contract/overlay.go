package contract

// SharedDiskPool is the sibling directory containing immutable data disks.
const SharedDiskPool = ".modavd-shared"

// WritableSystemMarker is the marker toggled by the existing execution bridge installer.
const WritableSystemMarker = "modavd-writable-system"

// SystemOverlayFiles are the only names shared by the two offline backup consumers.
func SystemOverlayFiles() [3]string {
	return [3]string{WritableSystemMarker, "system.img.qcow2", "vendor.img.qcow2"}
}
