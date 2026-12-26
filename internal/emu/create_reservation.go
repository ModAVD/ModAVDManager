package emu

import (
	"context"

	"modavd/internal/emu/provision"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// CreateReservation owns a slot's existing create lock until its queued job consumes
// it in Create or is canceled. The queue owns it until the worker takes it; it is
// not a new instance, and no instance metadata is written here.
type CreateReservation struct {
	path string
	lock *host.FileLock
}

// Release abandons an unused reservation. The create transaction owns the
// lock after take; releasing the reservation then does nothing.
func (r *CreateReservation) Release() {
	if r != nil && r.lock != nil {
		r.lock.Unlock()
		r.lock = nil
	}
}

func (r *CreateReservation) take(path string) (*host.FileLock, error) {
	if r.path != path || r.lock == nil {
		return nil, errs.New(errs.InvalidArgument, "为此次新建保留的实例编号已失效，请重新新建")
	}
	lock := r.lock
	r.lock = nil
	return lock, nil
}

// ReserveCreateIndexes reserves the indexes advertised by a batch before
// any member is admitted. A concurrent creator can win an index after
// FreeIndexes; verify it under the same create lock all creators use.
func (m *Manager) ReserveCreateIndexes(ctx context.Context, indexes []int) ([]*CreateReservation, error) {
	reservations := make([]*CreateReservation, 0, len(indexes))
	reserved := false
	defer func() {
		if !reserved {
			for _, r := range reservations {
				r.Release()
			}
		}
	}()
	for _, i := range indexes {
		if !root.ValidIndex(i) {
			return nil, errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", i)
		}
		if err := ctx.Err(); err != nil {
			return nil, errs.Wrap(errs.Canceled, err, "已取消")
		}
		lock, err := m.creationAttempt().Begin(ctx, i)
		if err != nil {
			return nil, err
		}
		reservations = append(reservations, &CreateReservation{path: m.lockPath(i, "create"), lock: lock})
		if len(provision.FilesOnDisk(m.Root, i)) != 0 {
			return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在", root.AvdName(i))
		}
	}
	reserved = true
	return reservations, nil
}
