package shutdown

import (
	"context"
	"time"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
)

// NextGuest is the session pinned to the selected macOS Next process.
type NextGuest interface {
	GuestID(context.Context) (string, error)
	Sync(context.Context) error
	EmuKill(context.Context) error
}

// DrainNext checks the boot identity on both sides of sync, then commits
// the draining state before sending emu kill. Never fall back to a host
// signal. A console deadline is inconclusive until the exit check.
func DrainNext(ctx context.Context, i int, s NextGuest, expected string, commit func(string) error) (bool, error) {
	id, err := s.GuestID(ctx)
	if err != nil || !contract.IsBootID(id) || expected != "" && expected != id {
		return false, emuboot.NextLeaseBusy(i)
	}
	if err := s.Sync(ctx); err != nil {
		return false, errs.Newf(errs.NotReady, "实例 %d 未能确认安卓数据已写入磁盘，未发送关机命令", i)
	}
	if again, err := s.GuestID(ctx); err != nil || again != id {
		return true, emuboot.NextLeaseBusy(i)
	}
	if err := commit(id); err != nil {
		return true, err
	}
	if err := contract.CtxErr(ctx); err != nil {
		return true, err
	}
	command, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = s.EmuKill(command)
	return true, nil
}
