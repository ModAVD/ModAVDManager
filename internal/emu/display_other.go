//go:build !darwin || !arm64 || !cgo

package emu

import (
	"context"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

func (*Manager) openNextDisplay(context.Context, int, host.Process, string) (host.Process, error) {
	return host.Process{}, errs.New(errs.Unsupported, "当前环境不支持带窗口启动游戏")
}
func (*Manager) nextDisplayTarget(int, host.Process) (host.Process, bool, bool) {
	return host.Process{}, false, true
}
func (*Manager) endNextDisplay(context.Context, root.NextLease, string) (bool, error) {
	return false, nil
}
func (*Manager) nextDisplayVisible(context.Context, int, string) (*WindowResult, error) {
	return nil, errs.New(errs.Unsupported, "当前环境不支持带窗口启动游戏")
}
