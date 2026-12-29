//go:build !darwin || !arm64 || !cgo

package root

// NativeDarwin reports whether this build has the macOS code that needs cgo: reports, component downloads and updates.
const NativeDarwin = false
