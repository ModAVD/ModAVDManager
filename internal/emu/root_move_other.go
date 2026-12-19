//go:build !windows

package emu

import (
	"context"
	"modavd/internal/errs"
)

func (*Manager) PrepareRootMove(context.Context, string) (*RootMovePreparation, error) {
	return nil, errs.New(errs.Unsupported, "准备移动整包目前仅支持 Windows")
}
