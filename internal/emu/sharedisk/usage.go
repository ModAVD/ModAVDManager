package sharedisk

import "path/filepath"

// Usage is the host allocation of the data disk. Charge SharedBytes once
// per object in a group of instances. HostBytes belongs to this instance.
type Usage struct {
	Object      string
	SharedBytes int64
	HostBytes   int64
}

// Measure uses the same header and marker checks as launch. A missing
// marker alone must not hide a valid shared reference.
func Measure(dir, local, overlay string) (Usage, bool) {
	path := filepath.Join(dir, overlay)
	id, err := Current(path)
	if err != nil || id == "" {
		return Usage{}, false
	}
	p := Plan{Volume: Volume{Overlay: path, Local: filepath.Join(dir, local)}}
	if err = p.describe(id); err != nil {
		return Usage{}, false
	}
	base, err := allocated(p.Local)
	if err != nil {
		return Usage{}, false
	}
	layer, err := allocated(path)
	if err != nil {
		return Usage{}, false
	}
	return Usage{Object: id, SharedBytes: p.Result.ImageBytes + p.Result.IndexBytes, HostBytes: base + layer}, true
}
