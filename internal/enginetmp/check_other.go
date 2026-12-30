//go:build !windows

package enginetmp

import "errors"

// Check has nothing to refuse: only the Windows engine gets its directory from this package.
func Check(string) error { return nil }

// OwnerOf is for Windows only.
func OwnerOf(string) (Owner, error) { return OwnerUnknown, errors.ErrUnsupported }
