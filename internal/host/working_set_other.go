//go:build !windows

package host

// TrimWorkingSet is unsupported outside Windows.
func TrimWorkingSet(Process) error { return errUnsupported }

// WindowProgramWindowState is unsupported outside Windows.
func WindowProgramWindowState(uint32) (WindowState, error) { return WindowState{}, errUnsupported }
