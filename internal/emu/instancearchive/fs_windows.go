//go:build windows

package instancearchive

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"modavd/internal/win"
)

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
	if len(vol) != 2 || vol[1] != ':' {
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
