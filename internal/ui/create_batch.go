package ui

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

const (
	batchQueued     = "queued"
	batchActive     = "active"
	batchNotStarted = "not_started"
)

// A createBatch belongs to one manager process and one specific submission, never to an instance index.
// Any retained member keeps the whole batch available for its status. jobs.mu guards its mutable fields.
type createBatch struct {
	id              string
	cancelRequested bool
	remaining       int
	members         []*job
}

type createBatchView struct {
	BatchID         string    `json:"batch_id"`
	CancelRequested bool      `json:"cancel_requested"`
	Jobs            []jobView `json:"jobs"`
}

type queuedCreate struct {
	j   *job
	ctx context.Context
	req emu.CreateRequest
}

func (b *createBatch) snapshot() createBatchView {
	out := createBatchView{BatchID: b.id, CancelRequested: b.cancelRequested, Jobs: make([]jobView, 0, len(b.members))}
	for _, j := range b.members {
		out.Jobs = append(out.Jobs, j.snapshot())
	}
	return out
}

func (s *server) startCreateBatch(w http.ResponseWriter, req emu.CreateRequest, count int) {
	indexes, err := s.mgr.FreeIndexesAt(count, req.StorageDir)
	if err != nil {
		writeError(w, err)
		return
	}
	reservations, err := s.mgr.ReserveCreateIndexes(s.jobCtx, indexes)
	if err != nil {
		writeError(w, err)
		return
	}
	b := &createBatch{id: "b" + rand.Text(), remaining: len(indexes)}
	queue := make([]queuedCreate, 0, len(indexes))
	s.jobs.mu.Lock()
	// Admit the whole batch before publishing or running any member. If another request took an index
	// after FreeIndexesAt, do not create a partial batch.
	for _, i := range indexes {
		if err := s.admissionError(kindCreate, i); err != nil {
			s.jobs.mu.Unlock()
			for _, r := range reservations {
				r.Release()
			}
			writeError(w, err)
			return
		}
	}
	for k, i := range indexes {
		r := req
		r.Index = &i
		if req.Title != "" {
			r.Title = fmt.Sprintf("%s %d", req.Title, k+1)
		}
		j, ctx := s.registerJobLocked(jobView{Kind: kindCreate, Index: i})
		j.createBatch = b
		j.createReservation = reservations[k]
		j.view.BatchID, j.view.BatchStage = b.id, batchQueued
		if k > 0 {
			j.view.Progress = &jobProgress{Step: batchQueued, Message: fmt.Sprintf("排队：等实例 %d 新建完", indexes[k-1]), Total: progressTotal}
		}
		b.members = append(b.members, j)
		queue = append(queue, queuedCreate{j: j, ctx: ctx, req: r})
	}
	s.jobs.prune()
	view := b.snapshot()
	for _, v := range view.Jobs {
		s.publishJob(v, false)
	}
	s.hub.requestRefresh()
	s.jobs.mu.Unlock()
	go s.runCreateBatch(queue)
	writeJSON(w, http.StatusAccepted, view)
}

// One worker owns the whole sequence; canceling a queued middle item cannot let its successor
// bypass an earlier active create. The transition from queued to active and group cancel share jobs.mu.
func (s *server) runCreateBatch(queue []queuedCreate) {
	for _, q := range queue {
		j := q.j
		s.jobs.mu.Lock()
		if j.view.State != stateRunning {
			s.jobs.mu.Unlock()
			continue
		}
		if q.ctx.Err() != nil {
			s.skipQueuedCreateLocked(j)
			s.publishJob(j.snapshot(), true)
			s.jobs.prune()
			s.jobs.mu.Unlock()
			continue
		}
		j.view.BatchStage = batchActive
		q.req.Reservation = j.createReservation
		j.createReservation = nil
		j.view.Progress = nil // no longer waiting for the previous instance
		v := j.snapshot()
		s.publishJob(v, true)
		s.jobs.mu.Unlock()

		s.logJobStart(v)
		b := s.newBackend(logx.New(s.jobLogSink(j)))
		s.runJob(q.ctx, j, b, func(ctx context.Context, j *job, b backend) (any, error) {
			defer q.req.Reservation.Release()
			if err := ctx.Err(); err != nil {
				return nil, errs.Wrap(errs.Canceled, err, "已取消")
			}
			if err := b.CreateSpaceError(q.req.StorageDir); err != nil {
				return nil, err
			}
			if err := ctx.Err(); err != nil {
				return nil, errs.Wrap(errs.Canceled, err, "已取消")
			}
			// The ordinary create transaction alone owns shutdown, final commit and error state.
			// Neither batch cancel nor this runner invokes Stop or Delete by instance index.
			return s.create(ctx, j, b, q.req)
		})
	}
}

// skipQueuedCreateLocked accounts for work never admitted by the worker. It did not touch the backend.
func (s *server) skipQueuedCreateLocked(j *job) {
	j.view.State, j.view.BatchStage = stateCanceled, batchNotStarted
	j.view.FinishedAt = time.Now().Format(time.RFC3339)
	j.view.Progress = nil
	j.view.Error = newErrorBody(errs.New(errs.Canceled, "已取消"))
	j.createBatch.remaining--
	j.createReservation.Release()
	j.createReservation = nil
	j.cancel(nil)
	close(j.done)
}

func (s *server) getCreateBatch(id string, cancel bool) (createBatchView, error) {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	for _, j := range s.jobs.list {
		b := j.createBatch
		if b == nil || b.id != id {
			continue
		}
		if cancel && !b.cancelRequested && b.remaining > 0 {
			b.cancelRequested = true
			for _, member := range b.members {
				if member.view.State != stateRunning {
					continue
				}
				if member.view.BatchStage == batchQueued {
					s.skipQueuedCreateLocked(member)
				} else {
					member.cancel(nil)
				}
			}
			// Retain any already completed results and report the group's new state to every tab.
			for _, member := range b.members {
				s.publishJob(member.snapshot(), false)
			}
			s.hub.requestRefresh()
			s.jobs.prune()
		}
		return b.snapshot(), nil
	}
	return createBatchView{}, errs.Newf(errs.NotFound, "没有批量新建任务 %s", id)
}

func (s *server) handleCreateBatchView(w http.ResponseWriter, r *http.Request) {
	s.respondCreateBatch(w, r, false)
}

func (s *server) handleCancelCreateBatch(w http.ResponseWriter, r *http.Request) {
	if !decode(w, r, &struct{}{}) {
		return
	}
	s.respondCreateBatch(w, r, true)
}

func (s *server) respondCreateBatch(w http.ResponseWriter, r *http.Request, cancel bool) {
	v, err := s.getCreateBatch(r.PathValue("id"), cancel)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}
