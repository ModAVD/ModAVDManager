//go:build windows

package ui

import (
	"context"
	"net/http"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

func (fakeBackend) RestoreBridge(_ context.Context, i int) (*emu.StartResult, error) {
	if i != 3 {
		return nil, errs.New(errs.NotReady, "no pending update")
	}
	return &emu.StartResult{Launched: true}, nil
}

func TestRestoreBridgeCanceledDuringVerification(t *testing.T) {
	h := newHarness(t, nil)
	j, err := h.s.startJob(kindBridgeRestore, 3, func(ctx context.Context, j *job, b backend) (any, error) {
		<-ctx.Done()
		return nil, errs.WithDetail(errs.New(errs.NotReady, "unverified").WithAdvice("restore again"), errs.BridgeRecovery, "true")
	})
	if err != nil {
		t.Fatal(err)
	}
	expect(t, h.do("POST", "/api/jobs/"+j.ID+"/cancel", nil), http.StatusOK, &jobView{})
	done := h.waitJob(j.ID, stateIs(stateCanceled))
	if done.Error == nil || done.Error.Advice != "restore again" || done.Error.Details[errs.BridgeRecovery] != "true" {
		t.Fatal(done)
	}
}

func TestRestoreBridgeJob(t *testing.T) {
	h := newHarness(t, nil)
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/bridge-restore", nil), http.StatusAccepted, &j)
	if j.Kind != kindBridgeRestore || j.Index != 3 || !bootJob(j.Kind) || kindLabel(j.Kind) != "恢复执行桥" {
		t.Fatal(j)
	}
	h.waitJob(j.ID, stateIs(stateDone))
	expect(t, h.do("POST", "/api/instances/4/bridge-restore", nil), http.StatusAccepted, &j)
	h.waitJob(j.ID, stateIs(stateFailed))
	expectError(t, h.do("POST", "/api/instances/3/bridge-restore", `{"force":true}`), http.StatusBadRequest, errs.Usage)
}
