package ui

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

func TestBatchReservationReleasePaths(t *testing.T) {
	for _, groupCancel := range []bool{false, true} {
		name := "individual-and-preflight"
		if groupCancel {
			name = "group"
		}
		t.Run(name, func(t *testing.T) {
			entered := make(chan int, 3)
			resume := make(chan struct{})
			calls := 0
			b := &batchTestBackend{
				create: func(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
					entered <- *req.Index
					select {
					case <-resume:
						return &emu.InstanceInfo{Index: *req.Index}, nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				},
				space: func() error {
					calls++
					if calls > 1 {
						return errs.New(errs.PrecheckFailed, "fixture disk full")
					}
					return nil
				},
			}
			s := newBatchTestServer(t, b)
			held := func(i int) bool {
				path := filepath.Join(b.reservationManager.Root.AvdHome(), "."+root.AvdName(i)+".create.lock")
				ok, err := host.ExclusiveLockHeld(path)
				if err != nil {
					t.Fatal(err)
				}
				return ok
			}
			batch := batchStart(t, s, 3)
			if batchWait(t, entered) != batch.Jobs[0].Index {
				t.Fatal("wrong active worker")
			}
			for _, j := range batch.Jobs {
				if !held(j.Index) {
					t.Fatalf("admitted slot %d not held", j.Index)
				}
			}
			if groupCancel {
				batchJSON(t, s, "POST", batchURL(batch.BatchID)+"/cancel", "{}", http.StatusOK, nil)
				batchDone(t, s, batch.Jobs[0].ID, stateCanceled)
				batchDone(t, s, batch.Jobs[1].ID, stateCanceled)
				batchDone(t, s, batch.Jobs[2].ID, stateCanceled)
			} else {
				batchJSON(t, s, "POST", "/api/jobs/"+batch.Jobs[1].ID+"/cancel", "{}", http.StatusOK, nil)
				batchDone(t, s, batch.Jobs[1].ID, stateCanceled)
				if held(batch.Jobs[1].Index) || !held(batch.Jobs[0].Index) || !held(batch.Jobs[2].Index) {
					t.Fatal("cancel released wrong reservation")
				}
				close(resume)
				batchDone(t, s, batch.Jobs[0].ID, stateDone)
				batchDone(t, s, batch.Jobs[2].ID, stateFailed)
			}
			for _, j := range batch.Jobs {
				if held(j.Index) {
					t.Fatalf("terminal %s slot %d leaked lock", j.ID, j.Index)
				}
			}
			select {
			case i := <-entered:
				t.Fatalf("unexpected worker started %d", i)
			default:
			}
		})
	}
}
