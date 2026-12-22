//go:build !darwin || !arm64

package root

import "path/filepath"

func rootCandidates(exe string) []string {
	dir := filepath.Dir(exe)
	return []string{dir, filepath.Dir(dir)}
}

func (r *Root) nextParentDir() string { return r.CoreDir() }

func platformComponentAdvice([]string) string { return "" }

func (r *Root) StockPreviewReady() bool { return r.LinuxPreviewReady() }
