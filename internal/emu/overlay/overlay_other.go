//go:build !windows

package overlay

import (
	"io"

	"modavd/internal/logx"
	"modavd/internal/root"
)

// RunBootOverlay is Windows only; nothing starts it elsewhere.
func RunBootOverlay(args []string, w io.Writer, _ func(r *root.Root, log *logx.Logger) *Service) int {
	return 4
}
