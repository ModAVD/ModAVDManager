//go:build !windows

package main

import (
	"os"
	"runtime/debug"
)

func sendCrashesTo(f *os.File) error { return debug.SetCrashOutput(f, debug.CrashOptions{}) }
