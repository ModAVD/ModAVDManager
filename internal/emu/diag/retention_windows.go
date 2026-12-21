//go:build windows

// Copyright 2026 Ji Mao Cai
package diag

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"modavd/internal/logx"
)

var setRetainedFileDisposition = syscall.NewLazyDLL("kernel32.dll").NewProc("SetFileInformationByHandle")

func snapshotLog(path string) (fs.FileInfo, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	const readAttributes = 0x80
	const openReparsePoint = 0x00200000
	handle, err := syscall.CreateFile(name, readAttributes, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, openReparsePoint|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	return file.Stat()
}

func holdDiagnosticDirectory(path string, expected fs.FileInfo) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	const readAttributes = 0x80
	const openReparsePoint = 0x00200000
	handle, err := syscall.CreateFile(name, readAttributes|1, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil,
		syscall.OPEN_EXISTING, openReparsePoint|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	info, err := file.Stat()
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !os.SameFile(expected, info) {
		file.Close()
		return nil, fmt.Errorf("诊断目录身份变化，未发布")
	}
	return file, nil
}

func openRetained(candidate LogFile) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(candidate.Path)
	if err != nil {
		return nil, err
	}
	const deleteAccess = 0x10000
	const readAttributes = 0x80
	const openReparsePoint = 0x00200000
	flags := uint32(openReparsePoint)
	access := uint32(deleteAccess | readAttributes)
	if candidate.Dir {
		flags |= syscall.FILE_FLAG_BACKUP_SEMANTICS
		access |= 1
	}
	handle, err := syscall.CreateFile(name, access, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil, syscall.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), candidate.Path)
	info, err := file.Stat()
	if err != nil || !os.SameFile(candidate.Info, info) || info.Mode()&os.ModeSymlink != 0 || info.IsDir() != candidate.Dir {
		file.Close()
		return nil, fmt.Errorf("日志身份已变化，未删除 %s", candidate.Name)
	}
	if !candidate.Dir && (!info.Mode().IsRegular() || info.Size() != candidate.Size || !info.ModTime().Equal(candidate.Mtime)) {
		file.Close()
		return nil, fmt.Errorf("日志内容已变化，未删除 %s", candidate.Name)
	}
	return file, nil
}

func disposeRetained(file *os.File) error {
	info := struct{ DeleteFile byte }{DeleteFile: 1}
	result, _, err := setRetainedFileDisposition.Call(file.Fd(), 4, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if result == 0 {
		if err == syscall.Errno(0) {
			return syscall.EINVAL
		}
		return err
	}
	return nil
}

func unlinkRetained(candidate LogFile, log *logx.Logger) UnlinkResult {
	file, err := openRetained(candidate)
	if errors.Is(err, os.ErrNotExist) {
		return UnlinkGone
	}
	if err != nil {
		log.Debugf("旧日志 %s 不能安全删除: %v", candidate.Name, err)
		return UnlinkFailed
	}
	defer file.Close()
	if candidate.Dir {
		entries, err := file.ReadDir(-1)
		if err != nil {
			log.Debugf("旧现场目录 %s 读不出，未删除: %v", candidate.Name, err)
			return UnlinkFailed
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() {
				return UnlinkFailed
			}
			info, err := snapshotLog(filepath.Join(candidate.Path, entry.Name()))
			if err != nil {
				return UnlinkFailed
			}
			child := LogFile{Path: filepath.Join(candidate.Path, entry.Name()), Name: entry.Name(), Size: info.Size(),
				Mtime: info.ModTime(), Info: info}
			if result := unlinkRetained(child, log); result == UnlinkFailed {
				return result
			}
		}
	}
	if err := disposeRetained(file); err != nil {
		log.Debugf("旧日志 %s 删除失败: %v", candidate.Name, err)
		return UnlinkFailed
	}
	return UnlinkRemoved
}
