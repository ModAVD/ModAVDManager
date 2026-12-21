//go:build !(darwin && arm64 && cgo) && !(linux && amd64)

package emu

import (
	"context"

	"modavd/internal/errs"
)

const GameSessionsSupported = false

func (*Manager) startGame(context.Context, int, StartOptions) (*StartResult, error) {
	return nil, errs.New(errs.Unsupported, "游戏会话只支持 Apple Silicon macOS 和 Linux x86_64")
}
