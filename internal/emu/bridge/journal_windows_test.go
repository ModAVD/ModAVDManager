//go:build windows

package bridge

import (
	"context"
	"errors"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/errs"
	"strings"
	"testing"
)

func TestStoppedRetryPreservesReason(t *testing.T) {
	s := Snapshot{Previous: strings.Repeat("1", 64), Payload: strings.Repeat("2", 64)}
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(emuboot.ErrStopped)
	dir := t.TempDir()
	err := s.BootFailure(ctx, dir, 9, errs.Wrap(errs.Canceled, context.Canceled, "已取消"), "")
	if !s.RetryBoot || errs.DetailsOf(err)[errs.Reason] != "stopped" || !errors.Is(err, context.Canceled) {
		t.Fatalf("failure %+v, err %v", s, err)
	}
	if got := Read(dir); got == nil || !got.RetryBoot {
		t.Fatalf("stopped retry not persisted: %+v", got)
	}
	if RetryableBootFailure(errs.Wrap(errs.Canceled, context.DeadlineExceeded, "deadline")) {
		t.Fatal("deadline alone allowed retry")
	}
}
