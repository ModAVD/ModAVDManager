//go:build !windows

package emu

import "modavd/internal/host"

func bootWindowClosing(host.Process) bool      { return false }
func retainBootCloseEvent(host.Process) func() { return func() {} }
