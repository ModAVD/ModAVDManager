// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"modavd/internal/errs"
)

// Options of a file dialog (FILEOPENDIALOGOPTIONS).
const (
	pickFolders     = 0x20
	fileSystemOnly  = 0x40
	pathMustExist   = 0x800
	fileMustExist   = 0x1000
	dontAddToRecent = 0x2000000
)

// Use the same Windows folder picker for Wails and the browser fallback.
// The page must never be able to name a directory to run a program from.
func pickGameFolder(title string) (string, error) {
	return openFileDialog(title, pickFolders|fileSystemOnly|pathMustExist|dontAddToRecent, "", errs.New(errs.Internal, "无法打开模拟器目录选择窗口"))
}

// apkDialog: the page cannot know where a file it is handed is stored, the dialog of Windows does (ModAVD/ModAVD#899).
const apkDialog = true

// pickAPKFile asks for an APK; the path is empty when the user canceled.
func pickAPKFile(title string) (string, error) {
	return openFileDialog(title, fileSystemOnly|pathMustExist|fileMustExist|dontAddToRecent, "*.apk", errs.New(errs.Internal, "无法打开安装包选择窗口"))
}

// openFileDialog shows the dialog of Windows and returns the path that was chosen, "" after a cancel. pattern, when
// there is one, is the only kind of file offered.
func openFileDialog(title string, flags uintptr, pattern string, failed error) (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentOle1)
	if int32(hr) < 0 {
		return "", failed
	}
	defer procCoUninitialize.Call()

	// IFileOpenDialog inherits IFileDialog and IModalWindow.
	type dialog struct {
		vt *struct {
			query, addRef, release, show                                   uintptr
			fileTypes, typeIndex, getIndex, advise, unadvise               uintptr
			setOptions, getOptions, defaultFolder, folder, getFolder       uintptr
			selection, name, getName, setTitle, okLabel, nameLabel, result uintptr
		}
	}
	clsid, _ := windows.GUIDFromString("{DC1C5A9C-E88A-4DDE-A5A1-60F82A20AEF7}")
	iid, _ := windows.GUIDFromString("{D57C7288-D4AD-4768-BE02-9D969532D960}")
	var d *dialog
	hr, _, _ = modole32.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsid)), 0, 1,
		uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&d)))
	if int32(hr) < 0 || d == nil {
		return "", failed
	}
	p := uintptr(unsafe.Pointer(d))
	defer syscall.SyscallN(d.vt.release, p)
	hr, _, _ = syscall.SyscallN(d.vt.setOptions, p, flags)
	if int32(hr) < 0 {
		return "", failed
	}
	if pattern != "" {
		spec, err := windows.UTF16PtrFromString(pattern)
		if err != nil {
			return "", failed
		}
		kind := struct{ name, spec *uint16 }{spec, spec} // COMDLG_FILTERSPEC
		hr, _, _ = syscall.SyscallN(d.vt.fileTypes, p, 1, uintptr(unsafe.Pointer(&kind)))
		if int32(hr) < 0 {
			return "", failed
		}
	}
	label, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return "", failed
	}
	hr, _, _ = syscall.SyscallN(d.vt.setTitle, p, uintptr(unsafe.Pointer(label)))
	if int32(hr) < 0 {
		return "", failed
	}
	hr, _, _ = syscall.SyscallN(d.vt.show, p, managerWindowInFront())
	if uint32(hr) == 0x800704c7 { // HRESULT_FROM_WIN32(ERROR_CANCELLED)
		return "", nil
	}
	if int32(hr) < 0 {
		return "", failed
	}
	type shellItem struct {
		vt *struct{ query, addRef, release, bind, parent, displayName uintptr }
	}
	var item *shellItem
	hr, _, _ = syscall.SyscallN(d.vt.result, p, uintptr(unsafe.Pointer(&item)))
	if int32(hr) < 0 || item == nil {
		return "", failed
	}
	q := uintptr(unsafe.Pointer(item))
	defer syscall.SyscallN(item.vt.release, q)
	var path *uint16
	const fileSystemPath = 0x80058000 // SIGDN_FILESYSPATH
	hr, _, _ = syscall.SyscallN(item.vt.displayName, q, fileSystemPath, uintptr(unsafe.Pointer(&path)))
	if int32(hr) < 0 || path == nil {
		return "", failed
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(path))
	return windows.UTF16PtrToString(path), nil
}

// managerWindowInFront is the manager's window while the user works in it, else 0. It belongs to a child process,
// and Windows gives the foreground to that one only: a dialog of ours without it as its owner can open behind it.
func managerWindowInFront() uintptr {
	hwnd := windows.GetForegroundWindow()
	class := make([]uint16, 64)
	if n, err := windows.GetClassName(hwnd, &class[0], int32(len(class))); err != nil || windows.UTF16ToString(class[:n]) != wailsWindowClass {
		return 0
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil {
		return 0
	}
	self, err := os.Executable()
	if err != nil {
		return 0
	}
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(p)
	image := make([]uint16, 32768)
	n := uint32(len(image))
	if err := windows.QueryFullProcessImageName(p, 0, &image[0], &n); err != nil || !strings.EqualFold(windows.UTF16ToString(image[:n]), self) {
		return 0
	}
	return uintptr(hwnd)
}
