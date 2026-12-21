//go:build windows

package instsettings

import (
	"io/fs"
	"os"
	"syscall"
)

// sharedFile reports whether path is a link to the settings file (a symbolic link or a junction) or the file has
// another name (a hard link): replacing path would leave the other name on the old content. A path that cannot be
// told apart from one is left alone too. Win32FileAttributeData has no link count, so the open handle is asked.
func sharedFile(path string, _ fs.FileInfo) bool {
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&fs.ModeSymlink != 0 {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info); err != nil {
		return true
	}
	return info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.NumberOfLinks > 1
}
