package sharedisk

import (
	"os"

	"golang.org/x/sys/windows"
	"modavd/internal/host"
	"modavd/internal/root"
)

const syncBeforeRangeQuery = true

func singleFile(path string, fi os.FileInfo) bool {
	info, ok := fileInfo(path, fi)
	return ok && info.NumberOfLinks == 1
}

func fileNumber(path string, fi os.FileInfo) uint64 {
	info, ok := fileInfo(path, fi)
	if !ok {
		return 0
	}
	return uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
}

func fileInfo(path string, fi os.FileInfo) (windows.ByHandleFileInformation, bool) {
	var info windows.ByHandleFileInformation
	f, err := root.OpenShared(path)
	if err != nil {
		return info, false
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil || !os.SameFile(fi, now) {
		return info, false
	}
	err = windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info)
	return info, err == nil && info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

func allocated(path string) (int64, error) {
	n, err := host.AllocatedFileBytes(path)
	return int64(n), err
}

// New object directories are published with a write-through move. Each
// individual file was already flushed and closed.
func syncDir(string) error { return nil }

func publishIndex(from, to string) error { return host.ReplaceFileDurable(from, to) }

func publish(from, to string) error {
	a, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_WRITE_THROUGH)
}
