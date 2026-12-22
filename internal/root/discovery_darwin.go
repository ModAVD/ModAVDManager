//go:build darwin && arm64

package root

import (
	"path/filepath"

	"modavd/internal/host"
)

func rootCandidates(exe string) []string {
	dir := filepath.Dir(exe)
	candidates := []string{dir, filepath.Dir(dir)}
	if bundleRoot := host.ManagerBundleRoot(exe); bundleRoot != "" {
		candidates = append(candidates, bundleRoot)
	}
	return candidates
}

// Google seals the entire emulator directory. Adding engine-next inside it
// invalidates the resource signature. A native program lease covers both.
func (r *Root) nextParentDir() string {
	if r.coreDir != "" {
		return r.coreDir
	}
	return r.RuntimeSDK()
}

func platformComponentAdvice(missing []string) string { return macOSMissingAdvice(missing) }

func (r *Root) StockPreviewReady() bool {
	return r.EmulatorPresentFor(NextEngineName) && darwinProgramFiles(r.EngineEmulatorDir())
}
