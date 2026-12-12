//go:build !windows

package emu

import "context"

func (*Manager) ArrangeWindows(context.Context) (int, error) {
	return 0, requireWindows()
}
