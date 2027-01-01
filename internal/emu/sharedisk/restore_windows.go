package sharedisk

import (
	"os"

	"golang.org/x/sys/windows"
	"modavd/internal/host"
)

// Deny new and existing writers until verification and sealing finish.
func openRestored(path string, seal bool) (*os.File, error) {
	if !seal {
		return host.OpenStableRead(path)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

func restoreChange(f *os.File) string { return host.FileChangeStamp(f) }
