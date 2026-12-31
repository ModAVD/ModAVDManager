package hostlaunch

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	procSHGetKnownFolderPath = syscall.NewLazyDLL("shell32.dll").NewProc("SHGetKnownFolderPath")
	procCoTaskMemFree        = syscall.NewLazyDLL("ole32.dll").NewProc("CoTaskMemFree")
)

// folderIDPictures is FOLDERID_Pictures {33E28130-4E1E-4676-835A-98395C3BC3BB}.
var folderIDPictures = syscall.GUID{Data1: 0x33E28130, Data2: 0x4E1E, Data3: 0x4676,
	Data4: [8]byte{0x83, 0x5A, 0x98, 0x39, 0x5C, 0x3B, 0xC3, 0xBB}}

// folderIDDownloads is FOLDERID_Downloads {374DE290-123F-4565-9164-39C4925E467B}.
var folderIDDownloads = syscall.GUID{Data1: 0x374DE290, Data2: 0x123F, Data3: 0x4565,
	Data4: [8]byte{0x91, 0x64, 0x39, 0xC4, 0x92, 0x5E, 0x46, 0x7B}}

// folderIDDesktop is FOLDERID_Desktop {B4BFCC3A-DB2C-424C-B029-7FE99A87C641}.
var folderIDDesktop = syscall.GUID{Data1: 0xB4BFCC3A, Data2: 0xDB2C, Data3: 0x424C,
	Data4: [8]byte{0xB0, 0x29, 0x7F, 0xE9, 0x9A, 0x87, 0xC6, 0x41}}

// PicturesDir is the known folder FOLDERID_Pictures of the current user: where Windows keeps it, also when the
// user moved it (to another drive, into OneDrive), which %USERPROFILE%\Pictures would miss. KF_FLAG_DEFAULT: an
// existing folder only, never created here.
func PicturesDir() (string, string) { return knownFolder(&folderIDPictures, "FOLDERID_Pictures") }

// DownloadsDir is FOLDERID_Downloads, looked up the same way: where the window saves the files the page exports.
func DownloadsDir() (string, string) { return knownFolder(&folderIDDownloads, "FOLDERID_Downloads") }

// DesktopDir is FOLDERID_Desktop, looked up the same way (OneDrive often has it): where 发送到桌面 puts a shortcut.
func DesktopDir() (string, string) { return knownFolder(&folderIDDesktop, "FOLDERID_Desktop") }

func knownFolder(id *syscall.GUID, name string) (string, string) {
	if err := procSHGetKnownFolderPath.Find(); err != nil {
		return "", err.Error()
	}
	var p *uint16
	hr, _, _ := procSHGetKnownFolderPath.Call(uintptr(unsafe.Pointer(id)), 0, 0,
		uintptr(unsafe.Pointer(&p)))
	if p != nil {
		defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	}
	if int32(hr) < 0 || p == nil {
		return "", fmt.Sprintf("SHGetKnownFolderPath(%s) 返回 0x%08X", name, uint32(hr))
	}
	n := 0
	for ptr := unsafe.Pointer(p); *(*uint16)(unsafe.Add(ptr, 2*n)) != 0; n++ {
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n)), ""
}
