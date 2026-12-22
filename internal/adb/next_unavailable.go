//go:build !darwin || !cgo

package adb

import "modavd/internal/root"

// Only the native Mac backend can certify release of an N11 registration.
func NextRegistrationClear(*root.Root, int) bool { return false }
