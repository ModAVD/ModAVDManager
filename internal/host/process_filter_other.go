//go:build !windows

package host

// ListProcessesMatching selects processes by name from the native snapshot.
// A nil predicate includes every process.
func ListProcessesMatching(match func(string) bool) ([]Process, error) {
	procs, err := ListProcesses()
	if err != nil || match == nil {
		return procs, err
	}
	out := procs[:0]
	for _, p := range procs {
		if match(p.Name) {
			out = append(out, p)
		}
	}
	return out, nil
}
