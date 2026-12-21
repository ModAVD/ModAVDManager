//go:build (darwin && arm64) || (linux && amd64)

package host

import "modavd/internal/posix"

func managerRootIdentity(path string) string { return posix.RootIdentity(path) }
