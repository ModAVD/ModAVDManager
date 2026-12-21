//go:build windows

package window

import (
	"fmt"
	"syscall"
	"unsafe"

	"modavd/internal/host"
)

var (
	openBootEvent   = syscall.NewLazyDLL("kernel32.dll").NewProc("OpenEventW")
	createBootEvent = syscall.NewLazyDLL("kernel32.dll").NewProc("CreateEventW")
)

func bootCloseName(q host.Process) *uint16 {
	name, _ := syscall.UTF16PtrFromString(fmt.Sprintf("Local\\ModAVD.BootClosing.%d.%d", q.PID, q.Created))
	return name
}

// QEMU creates and signals this event on close. Keep an unsignaled handle
// open while verifying the bridge so the signal survives a fast process
// exit, even if it falls entirely between two polls. Opening an existing
// event leaves its state unchanged.
func RetainBootCloseEvent(q host.Process) func() {
	if q.PID != 0 && q.Created != 0 {
		event, _, _ := createBootEvent.Call(0, 1, 0, uintptr(unsafe.Pointer(bootCloseName(q))))
		if event != 0 {
			return func() { syscall.CloseHandle(syscall.Handle(event)) }
		}
	}
	return func() {}
}

// QEMU keeps this manual-reset event signaled from window close to process
// exit. Ordinary window hiding, minimizing and bridge restarts do not set it.
func BootWindowClosing(q host.Process) bool {
	if q.PID == 0 || q.Created == 0 {
		return false
	}
	name := bootCloseName(q)
	event, _, _ := openBootEvent.Call(syscall.SYNCHRONIZE, 0, uintptr(unsafe.Pointer(name)))
	if event == 0 {
		return false
	}
	defer syscall.CloseHandle(syscall.Handle(event))
	state, err := syscall.WaitForSingleObject(syscall.Handle(event), 0)
	return err == nil && state == syscall.WAIT_OBJECT_0
}
