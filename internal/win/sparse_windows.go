//go:build windows

package win

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
