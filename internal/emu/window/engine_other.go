//go:build !linux || !amd64

package window

import "modavd/internal/host"

// The packaged launcher and window already share their discovery directory.
func bindWindowEngine(env []string, _ host.Process, _ int) []string { return env }
