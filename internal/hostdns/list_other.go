//go:build !windows

package hostdns

import "errors"

// list: only the Windows new engine is started with servers of our choice.
func list() ([]Server, error) { return nil, errors.ErrUnsupported }
