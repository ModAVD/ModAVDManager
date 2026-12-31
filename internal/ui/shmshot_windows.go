//go:build windows

package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// The frame comes from the emulator's shared memory through extras\modavd_extras.dll (ModAVDExtras), the same library
// MAA and MaaFramework use, so no format is parsed here. Nothing stays mapped between thumbnails: the library is
// loaded, one frame is copied, the handle is closed and the library is freed again. A manager that kept either would
// block a restarting emulator from creating a new frame mapping (ModAVD/ModAVD#210) and the root's own update from
// replacing the DLL.

const (
	sharedMemoryScreenshots = true
)

func (s *server) capturePlatformFrame(i int, e *shotEntry, shot *shotImage) ([]byte, string, error) {
	return s.captureSharedFrame(i, e, shot)
}

type mxOpenParams struct {
	Size        uint32
	_           uint32
	AdbAddress  *byte
	ConsolePort int32
	_           int32
	ClientName  *byte
	Flags       uint32
	TimeoutMs   int32
}

// shmMu: one capture at a time, so a library one capture frees is never in use by another.
var shmMu sync.Mutex

func shmFrame(rootDir, serial string, format uint32, reuse func(sharedFrame) bool) (sharedFrame, error) {
	dll := filepath.Join(rootDir, "extras", "modavd_extras.dll")
	if _, err := os.Stat(dll); err != nil {
		return sharedFrame{}, err
	}
	shmMu.Lock()
	defer shmMu.Unlock()
	lib, err := syscall.LoadLibrary(dll)
	if err != nil {
		return sharedFrame{}, err
	}
	defer syscall.FreeLibrary(lib)
	proc := func(name string) (uintptr, error) { return syscall.GetProcAddress(lib, name) }
	open, err1 := proc("modavd_open")
	closeH, err2 := proc("modavd_close")
	capture, err3 := proc("modavd_capture")
	if err := errors.Join(err1, err2, err3); err != nil {
		return sharedFrame{}, err
	}

	addr, err := syscall.BytePtrFromString(serial)
	if err != nil {
		return sharedFrame{}, err
	}
	name, _ := syscall.BytePtrFromString("ModAVD Manager")
	p := mxOpenParams{AdbAddress: addr, ClientName: name}
	p.Size = uint32(unsafe.Sizeof(p))
	var h uintptr
	if r, _, _ := syscall.SyscallN(open, uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&h))); int32(r) != mxOK {
		return sharedFrame{}, fmt.Errorf("modavd_open: %d", int32(r))
	}
	defer syscall.SyscallN(closeH, h)

	call := func(buf []byte, info *mxFrameInfo) int32 {
		var b, n uintptr
		if len(buf) > 0 {
			b, n = uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))
		}
		r, _, _ := syscall.SyscallN(capture, h, 0, uintptr(format), 0, b, n, uintptr(unsafe.Pointer(info)))
		runtime.KeepAlive(buf)
		return int32(r)
	}
	return captureNativeFrame(format, reuse, call)
}
