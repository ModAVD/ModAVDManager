package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// sendCrashesTo makes f the process's standard error handle, which the runtime looks up for every write. Not
// debug.SetCrashOutput: that leaves out an exception in a DLL (runtime.winthrow), which goes to the handle only.
// os.Stderr keeps the handle the process was started with.
func sendCrashesTo(f *os.File) error {
	return windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(f.Fd()))
}
