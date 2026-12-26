//go:build windows

package instancearchive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"modavd/internal/win"
)

// Reading holes in a large NTFS scratch image through the Windows file
// cache can temporarily consume space proportional to its virtual size.
// Only bypass the cache on the raw input. Applying -T none to both sides
// of compare breaks qcow2 header reads with the bundled qemu-img 2.12.
func rawInput(path string) string {
	// Marshal the local path as a value, including commas and backslashes.
	b, _ := json.Marshal(map[string]any{
		"driver": "raw",
		"file": map[string]any{
			"driver":   "file",
			"filename": path,
			"cache":    map[string]bool{"direct": true},
		},
	})
	return "json:" + string(b)
}

func makeSparse(f *os.File) error {
	var n uint32
	return windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil)
}
func publishNew(src, dst string) error {
	a, e := windows.UTF16PtrFromString(src)
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(dst)
	if e != nil {
		return e
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_WRITE_THROUGH)
}

func publishDirectory(src, dst string) error { return publishNew(src, dst) }

// LocalArchiveDir rejects a mapped network drive and linked parents before opening a selected backup.
func LocalArchiveDir(path string) bool {
	vol := filepath.VolumeName(path)
	if len(vol) != 2 || vol[1] != ':' || strings.Contains(path[len(vol):], ":") || !filepath.IsLocal(strings.TrimLeft(path[len(vol):], `/\`)) {
		return false
	}
	drive, e := windows.UTF16PtrFromString(vol + `\`)
	if e != nil {
		return false
	}
	switch windows.GetDriveType(drive) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
	default:
		return false
	}
	cur := vol + `\`
	for _, part := range strings.Split(strings.TrimPrefix(filepath.Dir(path), cur), `\`) {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		st, e := os.Lstat(cur)
		if e != nil || !st.IsDir() || st.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return false
		}
	}
	return true
}

// QEMU's Windows raw backend need not distinguish holes, but NTFS knows which data is allocated.
func rawAllocation(f *os.File, size int64) ([]byteRange, bool, error) {
	v, e := win.FileAllocatedRanges(f, size)
	if e == windows.ERROR_INVALID_FUNCTION || e == windows.ERROR_NOT_SUPPORTED {
		return nil, false, nil
	}
	r := make([]byteRange, 0, len(v))
	for _, x := range v {
		start := max(0, min(size, x.Offset))
		end := max(start, min(size, x.Offset+x.Length))
		if start < end {
			r = append(r, byteRange{start, end - start})
		}
	}
	return r, true, e
}
