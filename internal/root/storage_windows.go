//go:build windows && amd64

package root

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"modavd/internal/errs"
	"modavd/internal/host"
)

const hasStorageIdentity = true

// Only interpret these errors at the volume root, never on a child path.
func storageVolumeOffline(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, windows.ERROR_INVALID_DRIVE) || errors.Is(err, windows.ERROR_NOT_READY)
}

func fixedVolume(path string) bool {
	drive, err := windows.UTF16PtrFromString(filepath.VolumeName(path) + `\`)
	return err == nil && windows.GetDriveType(drive) == windows.DRIVE_FIXED
}

var storageVolumeFileSystem = host.VolumeFileSystem

// New destinations must support the same atomic replacements as disk growth and compaction.
func checkStorageVolume(parent string) error {
	name, err := storageVolumeFileSystem(parent)
	if err != nil {
		return err
	}
	switch strings.ToUpper(name) {
	case "NTFS", "REFS":
		return nil
	default:
		return errs.Newf(errs.Unsupported, "实例存放目录所在卷是 %s，请选择 NTFS 或 ReFS 卷上的文件夹", name)
	}
}

func storageLink(st fs.FileInfo) bool {
	attr, ok := st.Sys().(*syscall.Win32FileAttributeData)
	return !ok || attr.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func storageIdentity(dir string) (string, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || storageLink(st) {
		return "", fs.ErrInvalid
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return "", fs.ErrInvalid
	}
	return fmt.Sprintf("%08x:%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), nil
}

func publishStorageRecord(temp, path string) error {
	src, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// No MOVEFILE_REPLACE_EXISTING: a conflicting file belongs to someone else.
	if err := windows.MoveFileEx(src, dst, windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "rename", Old: temp, New: path, Err: err}
	}
	return nil
}
