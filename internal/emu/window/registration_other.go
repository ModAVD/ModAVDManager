//go:build !windows || !amd64

package window

import (
	"modavd/internal/avd"
	"modavd/internal/root"
)

func prepareWindowRegistration(*root.Root, *avd.Instance) (func() error, error) {
	return nil, nil
}
