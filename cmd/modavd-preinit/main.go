//go:build linux

// modavd-preinit is the first program of the patched Android 17 ramdisk (internal/preinit says what for). It starts its
// helpers and hands process 1 over to the init that it stands in front of.
package main

import (
	"os"
	"syscall"

	"modavd/internal/guestctl"
	"modavd/internal/preinit"
)

const helper = "modavd-preinit"

func main() {
	switch os.Args[0] {
	case helper:
		preinit.NameSystemPartition("/")
		return
	case guestctl.HelperName:
		guestctl.Main(os.Args)
		return
	}
	// Without the first helper the boot only takes longer, without the second a shutdown needs adb. They keep files 0 to
	// 2: a Go program that starts without them needs /dev/null, and the init that runs meanwhile is about to replace /dev.
	env := map[string][]string{guestctl.HelperName: guestctl.Env("/")}
	for _, name := range []string{helper, guestctl.HelperName} {
		_, _ = syscall.ForkExec("/init", []string{name}, &syscall.ProcAttr{Env: env[name], Files: []uintptr{0, 1, 2}})
	}
	for _, next := range preinit.Next {
		_ = syscall.Exec("/"+next, os.Args, os.Environ())
	}
	os.Exit(1)
}
