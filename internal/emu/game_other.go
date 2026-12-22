//go:build !(linux && amd64)

package emu

import (
	"context"

	"modavd/internal/errs"
)

func GameSessionsSupported() bool { return false }

func (*Manager) startGame(context.Context, int, StartOptions) (*StartResult, error) {
	return nil, errs.New(errs.Unsupported, "当前环境不支持带窗口启动游戏")
}
