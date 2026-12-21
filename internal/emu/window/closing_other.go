//go:build !windows

package window

import "modavd/internal/host"

func BootWindowClosing(host.Process) bool      { return false }
func RetainBootCloseEvent(host.Process) func() { return func() {} }
