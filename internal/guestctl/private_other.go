//go:build !windows

package guestctl

import "os"

func private(dir string) error { return os.Chmod(dir, 0o700) }
