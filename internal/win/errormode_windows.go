//go:build windows

package win

import "sync"

// Error modes of SetErrorMode. The hard-error message boxes are the ones
// Windows shows itself ("The code execution cannot proceed because X.dll was
// not found"): a child process inherits the mode it is created with.
const (
	// SemFailCriticalErrors: no critical-error box; the call fails with an error instead.
	SemFailCriticalErrors = 0x0001
	// SemNoGPFaultErrorBox: no general-protection-fault box.
	SemNoGPFaultErrorBox = 0x0002
	// SemNoOpenFileErrorBox: no box when a file cannot be found.
	SemNoOpenFileErrorBox = 0x8000
)

var (
	procSetErrorMode = modkernel32.NewProc("SetErrorMode")
	procGetErrorMode = modkernel32.NewProc("GetErrorMode")
	// errorModeMu serializes WithoutErrorDialogs: the error mode is process-wide.
	errorModeMu sync.Mutex
)

// SetErrorMode calls the Windows SetErrorMode and returns the previous mode.
func SetErrorMode(mode uint32) uint32 {
	prev, _, _ := procSetErrorMode.Call(uintptr(mode))
	return uint32(prev)
}

// GetErrorMode calls the Windows GetErrorMode.
func GetErrorMode() uint32 {
	mode, _, _ := procGetErrorMode.Call()
	return uint32(mode)
}

// WithoutErrorDialogs runs fn with the hard-error message boxes (a missing
// DLL, a GP fault) turned off and restores the previous error mode afterwards.
// A child created meanwhile inherits it, so setting it around a process start
// covers that process (and the helper that starts it) and nothing after it.
func WithoutErrorDialogs(fn func() error) error {
	errorModeMu.Lock()
	defer errorModeMu.Unlock()
	prev := SetErrorMode(SemFailCriticalErrors | SemNoGPFaultErrorBox | SemNoOpenFileErrorBox)
	defer SetErrorMode(prev)
	return fn()
}
