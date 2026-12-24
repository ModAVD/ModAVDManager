//go:build !windows

package windowprobe

import (
	"context"
	"errors"
	"io"
)

// RunWindowCapabilityProbe is only implemented by the Windows host backend.
func RunWindowCapabilityProbe(context.Context, string, []string, io.Writer) error {
	return errors.New("window capability probe requires Windows")
}
