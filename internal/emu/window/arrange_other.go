//go:build !windows

package window

import "context"

func (*ControlService) ArrangeWindows(context.Context) (int, error) {
	return 0, requireWindows()
}
