//go:build windows

package win

import (
	"runtime"
	"unsafe"
)

var (
	monitorFromWindow = moduser32.NewProc("MonitorFromWindow")
	setThreadDPI      = moduser32.NewProc("SetThreadDpiAwarenessContext")
)

type arrangeWindow struct {
	handle  uintptr
	pid     uint32
	frame   Rect
	toolbar int
}

// ArrangeEmulatorWindows tiles visible main windows in instance order, within
// the work area of the monitor each is already on.
func ArrangeEmulatorWindows(pids []uint32) (int, error) {
	return arrangeWindows(pids, emulatorWindows, IsEmulatorToolbar)
}

// ArrangeWindowPrograms tiles the visible main windows of the manager's window programs
// (WindowProgramWindows) the same way. The window program has no side toolbar.
func ArrangeWindowPrograms(pids []uint32) (int, error) {
	return arrangeWindows(pids, WindowProgramWindows, func(uintptr) bool { return false })
}

func arrangeWindows(pids []uint32, find func(uint32) ([]uintptr, error), toolbar func(uintptr) bool) (int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if setThreadDPI.Find() == nil {
		if previous, _, _ := setThreadDPI.Call(^uintptr(3)); previous != 0 { // per-monitor DPI aware v2
			defer setThreadDPI.Call(previous)
		}
	}

	groups := make(map[Rect][]arrangeWindow)
	for _, pid := range pids {
		handles, err := find(pid)
		if err != nil {
			return 0, err
		}
		window := arrangeWindow{pid: pid}
		var monitor uintptr
		for _, handle := range handles {
			g := GeometryOf(handle)
			if !g.Visible || g.Minimized || g.Cloaked || g.Frame.Width() <= 0 || g.Frame.Height() <= 0 {
				continue
			}
			if toolbar(handle) {
				window.toolbar = g.Frame.Width()
				continue
			}
			if window.handle != 0 {
				continue
			}
			window.handle, window.frame = handle, g.Frame
			monitor, _, _ = monitorFromWindow.Call(handle, 2) // MONITOR_DEFAULTTONEAREST
		}
		if window.handle != 0 {
			if area, ok := monitorWorkArea(monitor); ok {
				groups[area] = append(groups[area], window)
			}
		}
	}

	count := 0
	for area, group := range groups {
		for i, frame := range tileWindows(area, group) {
			window := group[i]
			g := GeometryOf(window.handle)
			if WindowProcessID(window.handle) != window.pid || !g.Visible || g.Minimized || g.Cloaked {
				continue
			}
			if g.Maximized {
				procShowWindowAsync.Call(window.handle, swShowNoActivate)
			}
			if MoveBootWindow(window.handle, frame, true) {
				count++
			}
		}
	}
	return count, nil
}

func monitorWorkArea(monitor uintptr) (Rect, bool) {
	var info struct {
		Size    uint32
		Monitor Rect
		Work    Rect
		Flags   uint32
	}
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, _ := procGetMonitorInfoW.Call(monitor, uintptr(unsafe.Pointer(&info)))
	return info.Work, ok != 0 && info.Work.Width() > 0 && info.Work.Height() > 0
}

func tileWindows(area Rect, windows []arrangeWindow) []Rect {
	if len(windows) < 2 {
		return nil
	}
	var best []Rect
	var bestArea int64
	var sideSpace int
	for _, window := range windows {
		sideSpace = max(sideSpace, window.toolbar)
	}
	for cols := 1; cols <= len(windows); cols++ {
		rows := (len(windows) + cols - 1) / cols
		width, height := area.Width()/cols, area.Height()/rows
		if width <= 2*sideSpace || height <= 0 {
			continue
		}
		var used int64
		tiles := make([]Rect, len(windows))
		for i, window := range windows {
			frame := window.frame
			// Qt can place its toolbar on either side of the main window.
			w, h := width-2*window.toolbar, height
			if int64(w)*int64(frame.Height()) > int64(h)*int64(frame.Width()) {
				w = max(1, int(int64(h)*int64(frame.Width())/int64(frame.Height())))
			} else {
				h = max(1, int(int64(w)*int64(frame.Height())/int64(frame.Width())))
			}
			x := area.Left + int32((i%cols)*width+(width-w)/2)
			y := area.Top + int32((i/cols)*height+(height-h)/2)
			tiles[i] = Rect{x, y, x + int32(w), y + int32(h)}
			used += int64(w) * int64(h)
		}
		if used > bestArea {
			best, bestArea = tiles, used
		}
	}
	return best
}
