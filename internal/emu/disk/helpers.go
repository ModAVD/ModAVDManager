// Package disk implements data-disk inspection, offline qcow2 compaction, automatic
// and Next-engine growth, automatic post-boot trim, and download-disk setup.
package disk

import (
	"fmt"
	"os"
	"strings"
	"time"

	"modavd/internal/emu/contract"
)

const (
	// CompactConverted is the per-mille progress reached right after qemu-img convert finishes.
	CompactConverted = 900
	statusMarker     = "--modavd-status--"
)

// GiB formats a byte count as "%.1f GB" (base-2 GiB, matching UI/CLI wording).
func GiB(b int64) string { return fmt.Sprintf("%.1f GB", float64(b)/(1<<30)) }

// DirHasEntries reports whether path is a directory containing at least one entry.
func DirHasEntries(path string) bool {
	es, err := os.ReadDir(path)
	return err == nil && len(es) > 0
}

// ProgressTicker runs tick every 500ms on a single goroutine; the returned stop func waits until it exits.
func ProgressTicker(tick func()) func() {
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				tick()
			}
		}
	}()
	return func() { close(stop); <-stopped }
}

// CompactWritten estimates per-mille conversion progress from the scratch file's current host allocation.
func CompactWritten(tmp string, total int64) int {
	if total <= 0 {
		return 0
	}
	st, err := os.Lstat(tmp)
	if err != nil || !st.Mode().IsRegular() {
		return 0
	}
	n, err := CompactHostBytes(tmp)
	if err != nil {
		n = st.Size()
	}
	return min(CompactConverted-1, int(float64(min(n, total))/float64(total)*CompactConverted))
}

// WatchCompact polls tmp's host allocation while qemu-img convert runs, emitting strictly increasing progress.
func WatchCompact(tmp string, total int64, progress func(contract.Progress)) func() {
	if progress == nil || total <= 0 {
		return func() {}
	}
	last := 0
	return ProgressTicker(func() {
		if done := CompactWritten(tmp, total); done > last {
			last = done
			progress(contract.Progress{Done: done, Total: contract.ProgressTotal})
		}
	})
}

func parseStatusLines(out string) map[string]string {
	lines := map[string]string{}
	for _, line := range contract.OutputLines(out) {
		key, value, _ := strings.Cut(line, ":")
		lines[key] = strings.TrimSpace(value)
	}
	return lines
}

func cutStatus(out string) (before, status string) {
	before, status, found := strings.Cut(out, statusMarker)
	if !found {
		return out, ""
	}
	return before, strings.TrimLeft(status, "\r\n")
}

func withStatus(start, remote string) string {
	return start + "; echo " + statusMarker + "; su 0 sh " + remote + " status"
}
