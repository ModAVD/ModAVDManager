//go:build !linux

package update

import (
	"errors"
	"io/fs"
)

// Only a Linux package is swapped this way (exchange_linux.go). The tests put their own here.
var (
	exchangePaths  = func(a, b string) error { return errors.ErrUnsupported }
	movePath       = func(from, to string) error { return errors.ErrUnsupported }
	pathID         = func(p string) (uint64, error) { return 0, errors.ErrUnsupported }
	syncFileSystem = func(p string) error { return errors.ErrUnsupported }
)

func executable(fs.FileInfo) bool { return true }
