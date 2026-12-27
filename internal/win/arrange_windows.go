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

// ArrangeTarget is one process whose main window takes part in ArrangeWindows.
type ArrangeTarget struct {
	PID uint32
	// Program: it is the manager's window program (WindowProgramWindows); false: a classic
	// engine's qemu (emulatorWindows, with its side toolbar).
	Program bool
}

// arrangeTarget is one target with the finder and toolbar test of its engine.
type arrangeTarget struct {
	pid     uint32
	find    func(uint32) ([]uintptr, error)
	toolbar func(uintptr) bool
}

func arrangeTargetsOf(targets []ArrangeTarget) []arrangeTarget {
	out := make([]arrangeTarget, 0, len(targets))
	for _, target := range targets {
		if target.Program {
			out = append(out, arrangeTarget{target.PID, WindowProgramWindows, func(uintptr) bool { return false }})
		} else {
			out = append(out, arrangeTarget{target.PID, emulatorWindows, IsEmulatorToolbar})
		}
	}
	return out
}

// ArrangeWindows tiles the visible main windows of targets in the given order, each within the
// work area of the monitor it is already on. Both engines' windows are found their own way but
// grouped together: a classic and a new engine's window on one screen are tiled as a pair, not
// skipped as two single windows.
func ArrangeWindows(targets []ArrangeTarget) (int, error) {
	return arrangeWindows(arrangeTargetsOf(targets))
}

// The window side of arranging, replaceable by tests.
var (
	arrangeGeometry        = GeometryOf
	arrangeWindowPID       = WindowProcessID
	arrangeShowNoActivate  = func(hwnd uintptr) { procShowWindowAsync.Call(hwnd, swShowNoActivate) }
	arrangeMove            = MoveBootWindow
	arrangeMonitorWorkArea = func(hwnd uintptr) (Rect, bool) {
		monitor, _, _ := monitorFromWindow.Call(hwnd, 2) // MONITOR_DEFAULTTONEAREST
		return monitorWorkArea(monitor)
	}
)

func arrangeWindows(targets []arrangeTarget) (int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if setThreadDPI.Find() == nil {
		if previous, _, _ := setThreadDPI.Call(^uintptr(3)); previous != 0 { // per-monitor DPI aware v2
			defer setThreadDPI.Call(previous)
		}
	}

	groups, err := arrangeGroups(targets, arrangeGeometry, arrangeMonitorWorkArea)
	if err != nil {
		return 0, err
	}
	count := 0
	for area, group := range groups {
		for i, frame := range tileWindows(area, group) {
			window := group[i]
			g := arrangeGeometry(window.handle)
			if arrangeWindowPID(window.handle) != window.pid || !g.Visible || g.Minimized || g.Cloaked {
				continue
			}
			if g.Maximized {
				arrangeShowNoActivate(window.handle)
			}
			if arrangeMove(window.handle, frame, true) {
				count++
			}
		}
	}
	return count, nil
}

// arrangeGroups finds the main window (and toolbar) of every target and groups them by monitor
// work area, in target order. How a window is found differs per engine; the grouping does not.
func arrangeGroups(targets []arrangeTarget, geometry func(uintptr) Geometry,
	area func(uintptr) (Rect, bool)) (map[Rect][]arrangeWindow, error) {
	groups := make(map[Rect][]arrangeWindow)
	for _, target := range targets {
		handles, err := target.find(target.pid)
		if err != nil {
			return nil, err
		}
		window := arrangeWindow{pid: target.pid}
		for _, handle := range handles {
			g := geometry(handle)
			if !g.Visible || g.Minimized || g.Cloaked || g.Frame.Width() <= 0 || g.Frame.Height() <= 0 {
				continue
			}
			if target.toolbar(handle) {
				window.toolbar = g.Frame.Width()
				continue
			}
			if window.handle != 0 {
				continue
			}
			window.handle, window.frame = handle, g.Frame
		}
		if window.handle != 0 {
			if work, ok := area(window.handle); ok {
				groups[work] = append(groups[work], window)
			}
		}
	}
	return groups, nil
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
			// A pair tiled in one row starts at the top of its monitor.
			if len(windows) == 2 && rows == 1 {
				y = area.Top
			}
			tiles[i] = Rect{x, y, x + int32(w), y + int32(h)}
			used += int64(w) * int64(h)
		}
		if used > bestArea {
			best, bestArea = tiles, used
		}
	}
	return best
}
