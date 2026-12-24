//go:build windows

package ui

import (
	"net/http"
	"testing"
	"time"

	"modavd/internal/emu"
)

// A copy accepted while a batch has an active member must use another number,
// not the first still-queued member. The fake guest backend uses actual root
// reservation locks, and this goes through the normal HTTP admission path.
func TestQueuedCreateDoesNotLoseSlotToClone(t *testing.T) {
	h := newHarness(t, nil)
	gate := make(chan struct{})
	defer close(gate)
	h.f.mu.Lock()
	h.f.createGate = gate
	h.f.mu.Unlock()
	var resp createBatchView
	expect(t, h.do("POST", "/api/instances", map[string]any{"count": 3}), http.StatusAccepted, &resp)
	h.waitJob(resp.Jobs[1].ID, func(v jobView) bool { return v.BatchStage == batchQueued })
	end := time.Now().Add(time.Second)
	for {
		h.f.mu.Lock()
		n := len(h.f.created)
		h.f.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("first worker not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.f.put(resp.Jobs[0].Index, emu.StatusCreating)
	var clone jobView
	expect(t, h.do("POST", "/api/instances/3/clone", map[string]any{"title": "copy"}), http.StatusAccepted, &clone)
	h.waitJob(clone.ID, stateIs(stateDone))
	h.f.mu.Lock()
	_, stoleNext := h.f.instances[resp.Jobs[1].Index]
	_, stoleLast := h.f.instances[resp.Jobs[2].Index]
	_, copied := h.f.instances[9]
	h.f.mu.Unlock()
	if stoleNext || stoleLast || !copied {
		t.Errorf("clone did not skip queued %d and %d", resp.Jobs[1].Index, resp.Jobs[2].Index)
	}
	expect(t, h.do("POST", "/api/create-batches/"+resp.BatchID+"/cancel", "{}"), http.StatusOK, nil)
}
