//go:build !darwin

package host

import "os"

func syncPrivateFile(f *os.File) error { return f.Sync() }
