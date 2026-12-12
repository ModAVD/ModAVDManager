//go:build windows

package cli

import (
	"context"
	"strings"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

func TestBridgeUpdateRecoveryCommands(t *testing.T) {
	h := newHarness()
	for _, action := range []string{"restore", "keep-current"} {
		r := h.run(t, nil, "--json", "bridge", "3", strings.ToUpper(action))
		if r.code != 0 || !strings.Contains(r.stdout, action) || h.fake.calls[len(h.fake.calls)-1] != "bridge 3 "+action {
			t.Fatal(r, h.fake.calls)
		}
		help := h.run(t, nil, "bridge", "--help")
		if help.code != 0 || !strings.Contains(help.stdout, action) {
			t.Fatal(help)
		}
	}
	if r := h.run(t, nil, "bridge", "3", "discard"); r.code != 2 || !strings.Contains(r.stderr, "restore") {
		t.Fatal(r)
	}
}

func TestBridgeUpdateRecoveryAdviceAfterCancel(t *testing.T) {
	h := newHarness()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.fake.start = func(context.Context, int, emu.StartOptions) (*emu.StartResult, error) {
		cancel()
		return nil, errs.WithDetail(errs.New(errs.NotReady, "failed").WithAdvice("modavd bridge 3 restore"), errs.BridgeRecovery, "true")
	}
	r := h.run(t, ctx, "start", "3", "--json")
	if r.code != 8 || !strings.Contains(r.stdout, "modavd bridge 3 restore") || !strings.Contains(r.stdout, "bridge_recovery") {
		t.Fatal(r)
	}
}
