//go:build !darwin || !arm64 || !cgo

package root

// NativeDarwin reports whether this build has the macOS code that needs cgo: reports, component downloads,
// updates and the window of an instance.
const NativeDarwin = false
