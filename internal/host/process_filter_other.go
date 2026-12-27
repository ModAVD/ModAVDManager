//go:build !windows

package host

import "slices"

// ListProcessesMatching keeps the platform's native snapshot and error behavior.
func ListProcessesMatching(match func(string) bool) ([]Process, error) {
	procs, err := ListProcesses()
	if err != nil || match == nil {
		return procs, err
	}
	return slices.DeleteFunc(procs, func(p Process) bool { return !match(p.Name) }), nil
}
