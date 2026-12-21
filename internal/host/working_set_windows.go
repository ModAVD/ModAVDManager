//go:build windows

package host

import (
	"fmt"
	"os"

	"modavd/internal/win"

	"golang.org/x/sys/windows"
)

var procEmptyWorkingSet = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32EmptyWorkingSet")

// TrimWorkingSet asks Windows to remove resident pages from p's working set.
// It does not free guest allocations or promise to reduce commit. Callers
// must decide when a potential burst of page faults is acceptable.
func TrimWorkingSet(p Process) error {
	if p.PID == 0 || p.Created == 0 {
		return fmt.Errorf("trim working set: missing process identity")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_SET_QUOTA, false, p.PID)
	if err != nil {
		return fmt.Errorf("open process %d to trim working set: %w", p.PID, err)
	}
	defer windows.CloseHandle(h)

	// Check the same handle used for the trim, not a second lookup by PID.
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return fmt.Errorf("read identity of process %d to trim working set: %w", p.PID, err)
	}
	if uint64(created.HighDateTime)<<32|uint64(created.LowDateTime) != p.Created {
		return fmt.Errorf("trim working set: process %d identity changed: %w", p.PID, os.ErrProcessDone)
	}

	if err := procEmptyWorkingSet.Find(); err != nil {
		return fmt.Errorf("resolve K32EmptyWorkingSet: %w", err)
	}
	if ok, _, err := procEmptyWorkingSet.Call(uintptr(h)); ok == 0 {
		return fmt.Errorf("trim working set of process %d: %w", p.PID, err)
	}
	return nil
}

// WindowProgramWindowState reads the desktop window program's window state, not QEMU's.
func WindowProgramWindowState(pid uint32) (WindowState, error) {
	s, err := win.WindowProgramWindowState(pid)
	return WindowState(s), err
}
