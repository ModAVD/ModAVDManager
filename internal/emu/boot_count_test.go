package emu

import (
	"context"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/bootcount"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
)

func TestStartCountsBootsOnly(t *testing.T) {
	oldBoot, oldCount := startBootedStep, startCountBoot
	t.Cleanup(func() { startBootedStep, startCountBoot = oldBoot, oldCount })
	for name, c := range map[string]struct {
		res  *StartResult
		err  error
		want int
	}{
		"booted":          {&StartResult{Launched: true}, nil, 1},
		"already running": {&StartResult{}, nil, 0},
		"canceled wait":   {nil, context.Canceled, 0},
		"attach failed":   {nil, gameWindowError(), 0},
		"launcher failed": {nil, errs.New(errs.LaunchFailed, "x"), 1},
		"boot failed":     {nil, errs.New(errs.Timeout, "x"), 1},
		"refused":         {nil, errs.New(errs.Busy, "x"), 0},
		"canceled":        {&StartResult{Launched: true}, errs.New(errs.Canceled, "x"), 0},
	} {
		counted := 0
		startCountBoot = func(func() (bootcount.Boot, bool)) { counted++ }
		startBootedStep = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) { return c.res, c.err }
		res, err := (&Manager{Log: logx.Nop()}).Start(t.Context(), 1, StartOptions{})
		if res != c.res || err != c.err {
			t.Errorf("%s: the start's own result changed: %v %v", name, res, err)
		}
		if counted != c.want {
			t.Errorf("%s: counted %d times, want %d", name, counted, c.want)
		}
	}
}

func TestBootCountOf(t *testing.T) {
	plain := jsonord.NewObject().Obj()
	plain.Set(avd.DataEncryptionKey, jsonord.NewString(avd.DataEncryptionNone))
	for _, c := range []struct {
		kind engine.Kind
		meta *jsonord.Obj
		want bootcount.Boot
		ok   bool
	}{
		{engine.Classic, nil, bootcount.Boot{Android: "14", Encrypted: true, Result: "ok"}, true},
		{engine.Next, nil, bootcount.Boot{Android: "17", Encrypted: true, Result: "ok"}, true},
		{engine.Next, plain, bootcount.Boot{Android: "17", Result: "ok"}, true},
		{engine.Unknown, nil, bootcount.Boot{Encrypted: true, Result: "ok"}, false},
	} {
		if got, ok := bootCountOf(c.kind, c.meta, "ok"); got != c.want || ok != c.ok {
			t.Errorf("%s: %+v %v", c.kind, got, ok)
		}
	}
}
