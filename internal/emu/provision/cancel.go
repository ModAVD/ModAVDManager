package provision

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// A stop requests cancellation on disk so the creator, even in another process, also stops between boots and cannot
// report success after an interrupted final shutdown. The stop lock serializes requests with the start / end of an
// attempt; the create lock keeps its cancellation file from being reused by a later attempt.
func (m Attempt) CancelPath(i int) string {
	return filepath.Join(m.Root.AvdHome(), "."+root.AvdName(i)+".create.cancel")
}

// RequestCancelLocked records an external stop; the caller holds the instance stop lock.
func (m Attempt) RequestCancelLocked(i int) error { return os.WriteFile(m.CancelPath(i), nil, 0600) }

func (m Attempt) Canceled(i int) bool { return fileOrDirExists(m.CancelPath(i)) }

// Begin clears a dead attempt's cancellation before publishing the new attempt to Stop.
func (m Attempt) Begin(ctx context.Context, i int) (*host.FileLock, error) {
	stop, err := m.LockStop(ctx, i)
	if err != nil {
		return nil, err
	}
	defer stop.Unlock()
	lock, err := m.TryCreate(ctx, i)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(m.CancelPath(i)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		lock.Unlock()
		return nil, errs.Wrap(errs.Internal, err, "清理新建取消标记失败")
	}
	return lock, nil
}

// WatchCancel stops the setup's context when another process requests cancellation. Its caller must stop
// and join the watcher before removing the file or releasing the create lock.
func (m Attempt) WatchCancel(ctx context.Context, cancel context.CancelFunc, i int) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			if m.Canceled(i) {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return done
}

// Finish shares the stop lock with external cancellation: either a request wins and this fails, or this
// finishes first and a later stop sees a ready, offline instance. A late cancel can never be erased by success.
func (m Attempt) Finish(ctx context.Context, i int) error {
	stop, err := m.LockStop(ctx, i)
	if err != nil {
		return err
	}
	defer stop.Unlock()
	if m.Canceled(i) {
		return errs.New(errs.Canceled, "新建初始化已被关机打断")
	}
	if err := ctx.Err(); err != nil {
		return errs.Wrap(errs.Canceled, err, "已取消")
	}
	return m.Set(i, "", "", "")
}
