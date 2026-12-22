//go:build linux || (darwin && (!arm64 || !cgo))

package host

import (
	"os/exec"

	"modavd/internal/posix"
)

func bindCommand(cmd *exec.Cmd) { posix.BindCommand(cmd) }
