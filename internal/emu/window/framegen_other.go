//go:build !windows

package window

import (
	"context"
	"errors"
)

func askWindowProgram(context.Context, string) ([]byte, error) { return nil, errors.ErrUnsupported }
