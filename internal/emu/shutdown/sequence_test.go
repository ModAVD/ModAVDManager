package shutdown

import (
	"context"
	"errors"
	"testing"
	"time"

	"modavd/internal/logx"
)

func TestGracefulCancellationCannotEscalate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ops := Ops{Prepare: func() (string, string) { return "", "" }, Home: func(time.Duration) (bool, string) { return false, "" }, Sync: func(time.Duration) (bool, string) { return true, "" }, Graceful: func(time.Duration) string { cancel(); return "interrupted" }}
	method, _, err := DefaultPolicy().Run(ctx, logx.Nop(), 1, false, time.Now(), ops)
	if method != "graceful" || !errors.Is(err, context.Canceled) {
		t.Fatalf("%q %v", method, err)
	}
}
func TestGracefulStopDoesNotTerminate(t *testing.T) {
	ops := Ops{Prepare: func() (string, string) { return "", "" }, Home: func(time.Duration) (bool, string) { return false, "" }, Sync: func(time.Duration) (bool, string) { return true, "" }, Graceful: func(time.Duration) string { return "" }}
	method, synced, err := DefaultPolicy().Run(context.Background(), logx.Nop(), 1, false, time.Now(), ops)
	if err != nil || method != "graceful" || !synced {
		t.Fatalf("%q %v %v", method, synced, err)
	}
}
