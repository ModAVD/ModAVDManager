package emu

import (
	"context"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/logx"
)

func TestGameRejectsInvalidRequestsBeforeBoot(t *testing.T) {
	old := startBootedStep
	t.Cleanup(func() { startBootedStep = old })
	startBootedStep = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		t.Fatal("invalid game request reached boot")
		return nil, nil
	}
	m := &Manager{Log: logx.Nop()}
	target := &AppTarget{Package: "com.example.app"}
	for _, o := range []StartOptions{
		{Game: true, Window: true},
		{Game: true, Launch: target, Headless: true},
		{Game: true, Launch: target, Window: true, Headless: true},
		{Game: true, Window: true, Launch: &AppTarget{Package: "bad;exit"}},
		{WaitGame: true, Launch: target},
	} {
		if _, err := m.Start(t.Context(), 3, o); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("invalid game start %+v: %v", o, err)
		}
	}
}
