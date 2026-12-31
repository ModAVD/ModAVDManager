//go:build !darwin || !cgo

package adb

import (
	"context"
	"time"

	"modavd/internal/root"
)

func OpenNextConsole(context.Context, *root.Root, int, int, time.Duration) (*ConsoleConn, error) {
	return nil, nextIdentityError()
}
