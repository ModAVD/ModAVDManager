//go:build !windows

package hostframegen

// NativeSupported is a build-specific capability; callers never probe the host OS.
const NativeSupported = false
