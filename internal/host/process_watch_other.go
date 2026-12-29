//go:build !windows

package host

import "context"

// ProcessIdentity returns the process name and creation time for a known PID.
func ProcessIdentity(pid uint32) (Process, bool) { return FindProcess(pid) }

func waitExitOrCancel(context.Context, Process) bool { return false }
