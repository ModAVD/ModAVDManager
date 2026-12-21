//go:build !windows && (!darwin || !cgo) && (!linux || !amd64)

package host

func ExclusiveLockHeld(string) (bool, error) { return false, errUnsupported }
