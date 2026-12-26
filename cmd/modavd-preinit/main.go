//go:build linux

// modavd-preinit is the first program of the patched Android 17 ramdisk (internal/preinit says what for). It starts a
// helper and hands process 1 over to the init that it stands in front of.
package main

import (
	"os"
	"syscall"

	"modavd/internal/preinit"
)

const helper = "modavd-preinit"

func main() {
	if os.Args[0] == helper {
		preinit.NameSystemPartition("/")
		return
	}
	// Without the helper the boot only takes longer.
	_, _ = syscall.ForkExec("/init", []string{helper}, &syscall.ProcAttr{})
	for _, next := range preinit.Next {
		_ = syscall.Exec("/"+next, os.Args, os.Environ())
	}
	os.Exit(1)
}
