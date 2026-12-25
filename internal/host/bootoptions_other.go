//go:build !windows

package host

import "errors"

// ReadBootOptions: only Windows has them.
func ReadBootOptions() (BootOptions, error) { return nil, errors.ErrUnsupported }
