//go:build windows

package win

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ImplicitSparseSize recognizes volumes that create holes on seek but
// expose neither the sparse attribute nor NTFS range queries. In that
// case GetCompressedFileSizeW can return EOF even for a mostly empty file.
// Keep the native sparse and compression APIs authoritative elsewhere.
func ImplicitSparseSize(path string) (int64, bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	// FILE_STANDARD_INFO begins with AllocationSize and EndOfFile.
	var info [3]int64
	if windows.GetFileInformationByHandleEx(h, windows.FileStandardInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))) != nil ||
		info[0] < 0 || info[1] < 4096 || info[0] >= info[1] {
		return 0, false
	}
	var flags uint32
	if windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, &flags, nil, 0) != nil || flags&windows.FILE_SUPPORTS_SPARSE_FILES != 0 {
		return 0, false
	}
	var attr windows.ByHandleFileInformation
	const excluded = windows.FILE_ATTRIBUTE_SPARSE_FILE | windows.FILE_ATTRIBUTE_COMPRESSED | windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_DIRECTORY
	if windows.GetFileInformationByHandle(h, &attr) != nil || attr.FileAttributes&excluded != 0 {
		return 0, false
	}
	return info[0], true
}

// FileRange is one range of a file that is really allocated on disk (FILE_ALLOCATED_RANGE_BUFFER).
type FileRange struct {
	Offset int64
	Length int64
}

// FileAllocatedRanges lists the allocated ranges of f within [0, logical). FSCTL_QUERY_ALLOCATED_RANGES answers a
// sparse file's real clusters; a plain file comes back as one range covering it.
func FileAllocatedRanges(f *os.File, logical int64) ([]FileRange, error) {
	const maxOut = 1024
	out := make([]FileRange, maxOut)
	var ranges []FileRange
	for start := int64(0); start < logical; {
		in := FileRange{Offset: start, Length: logical - start}
		var returned uint32
		err := windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_QUERY_ALLOCATED_RANGES,
			(*byte)(unsafe.Pointer(&in)), uint32(unsafe.Sizeof(in)),
			(*byte)(unsafe.Pointer(&out[0])), uint32(len(out))*uint32(unsafe.Sizeof(out[0])), &returned, nil)
		if err != nil && err != windows.ERROR_MORE_DATA {
			return nil, err
		}
		n := int(returned) / int(unsafe.Sizeof(out[0]))
		for _, r := range out[:n] {
			if r.Length > 0 {
				ranges = append(ranges, r)
			}
		}
		if err == nil {
			break
		}
		if n == 0 || out[n-1].Offset+out[n-1].Length <= start {
			return nil, windows.ERROR_INVALID_DATA
		}
		start = out[n-1].Offset + out[n-1].Length
	}
	return ranges, nil
}
