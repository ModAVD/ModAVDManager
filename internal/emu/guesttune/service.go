// Package guesttune applies independent per-instance Android settings.
package guesttune

import (
	"context"
	"time"

	"modavd/internal/adb"
	"modavd/internal/logx"
	"modavd/internal/root"
)

type Service struct {
	Root            *root.Root
	Log             *logx.Logger
	ADB             *adb.Client
	Su              func(context.Context, int, string, time.Duration) adb.Result
	Shell           func(context.Context, int, string, time.Duration) adb.Result
	PushGuestScript func(context.Context, int, string) (string, bool)
}
