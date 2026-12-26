//go:build windows

package win

import "time"

const (
	hwndTopmost = ^uintptr(0) // HWND_TOPMOST (-1)
	swRestore   = 9
	raiseWait   = time.Second // for a window that is hidden or minimized to come up
)

// The window side of RaiseWindow, replaceable by tests: a test never takes the foreground from the user.
var (
	raiseGeometry   = GeometryOf
	raiseShow       = func(hwnd, cmd uintptr) { procShowWindowAsync.Call(hwnd, cmd) }
	raiseForeground = func(hwnd uintptr) bool { r, _, _ := procSetForegroundWindow.Call(hwnd); return r != 0 }
	raiseTopmost    = func(hwnd uintptr) bool {
		style, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlExStyle)
		return style&wsExTopmost != 0
	}
	raisePlace = func(hwnd, after uintptr) {
		procSetWindowPos.Call(hwnd, after, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpAsyncWindowPos)
	}
)

// RaiseWindow brings the main window of process pid in front of the other windows, showing or restoring it first: a
// classic engine's qemu, or the manager's window program (program). found is false when it has none.
//
// Windows gives the foreground only to a program the user is working with, and that is the manager's window, not the
// server behind it. Where it refuses, the window is put on top without the keyboard focus: above all for a moment, then
// back among the ordinary ones, where it stays the first.
func RaiseWindow(pid uint32, program bool) (found bool, err error) {
	target := arrangeTargetsOf([]ArrangeTarget{{PID: pid, Program: program}})[0]
	if pid == 0 {
		return false, nil
	}
	handles, err := target.find(pid)
	if err != nil {
		return false, err
	}
	for _, hwnd := range handles {
		if !target.toolbar(hwnd) {
			raise(hwnd)
			return true, nil
		}
	}
	return false, nil
}

func raise(hwnd uintptr) {
	if g := raiseGeometry(hwnd); g.Minimized {
		raiseShow(hwnd, swRestore)
	} else if !g.Visible {
		raiseShow(hwnd, swShow)
	}
	for deadline := time.Now().Add(raiseWait); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if g := raiseGeometry(hwnd); g.Visible && !g.Minimized {
			break
		}
	}
	if raiseForeground(hwnd) || raiseTopmost(hwnd) {
		return
	}
	raisePlace(hwnd, hwndTopmost)
	raisePlace(hwnd, hwndNoTopmost)
}
