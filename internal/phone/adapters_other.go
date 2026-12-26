//go:build !windows

package phone

import "errors"

// adapters: the phone port is only offered on Windows for now (Options.Supported).
func adapters() ([]Adapter, error) { return nil, errors.New("not on this platform") }
