package update

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

// The swap of a Linux package is tested here with calls that do the same in more than one step.
func init() {
	exchangePaths = func(a, b string) error {
		tmp := a + ".exchange"
		return errors.Join(movePath(a, tmp), movePath(b, a), movePath(tmp, b))
	}
	movePath = func(from, to string) error { return rename(from, to) }
	pathID = func(p string) (uint64, error) {
		st, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		if !st.Mode().IsRegular() && !st.IsDir() {
			return 0, errors.New(p + " is a link or a special file")
		}
		name, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return 0, err
		}
		h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return 0, err
		}
		defer windows.CloseHandle(h)
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(h, &info); err != nil {
			return 0, err
		}
		return uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow), nil
	}
	syncFileSystem = func(string) error { return nil }
}
