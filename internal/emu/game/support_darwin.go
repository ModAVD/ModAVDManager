//go:build darwin && arm64 && cgo

package game

// The caller supplies the verified display selected for this launch.
func Supported(displayReady bool) bool { return displayReady }
