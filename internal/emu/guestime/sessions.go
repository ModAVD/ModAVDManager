package guestime

import (
	"context"
	"errors"
	"sync"
	"time"

	"modavd/internal/typing"
)

// keepIdle: the IME takes one connection at a time, and the window of another process may want it.
const keepIdle = 15 * time.Second

type connection interface {
	Alive() bool
	Send(ctx context.Context, ops []typing.Op) error
	Close()
}

// connect is Open; a test replaces it.
var connect = func(ctx context.Context, port int, serial string) (connection, error) {
	s, err := Open(ctx, port, serial)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Sessions are the connections that are kept while somebody types, one for each instance. A nil *Sessions has none.
type Sessions struct {
	// Set at construction on the isolated, unrooted Next transport only.
	Verify func(i, port int, serial string) bool
	mu     sync.Mutex
	of     map[int]*kept
}

type kept struct {
	mu   sync.Mutex
	conn connection
	idle *time.Timer
}

func (t *Sessions) at(i int) *kept {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.of == nil {
		t.of = map[int]*kept{}
	}
	if t.of[i] == nil {
		t.of[i] = &kept{}
	}
	return t.of[i]
}

// drop: the lock is held.
func (k *kept) drop() {
	if k.idle != nil {
		k.idle.Stop()
	}
	if k.conn != nil {
		k.conn.Close()
		k.conn = nil
	}
}

// Has says that there is a connection to instance i, so the process it was made to still runs.
func (t *Sessions) Has(i int) bool {
	k := t.at(i)
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.conn != nil && k.conn.Alive()
}

// Send types ops into instance i over the connection there is or a new one. One that had
// ended since the last time took nothing, so the same goes over another; whatever else fails is not repeated, for a part
// of it may have arrived. The connection stays until Close, or until nothing was typed for keepIdle.
func (t *Sessions) Send(ctx context.Context, i, port int, serial string, ops []typing.Op) error {
	k := t.at(i)
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.conn != nil && !k.conn.Alive() {
		k.drop()
	}
	var err error
	for {
		old := k.conn != nil
		if !old {
			var conn connection
			var err error
			if t.Verify != nil {
				conn, err = openSession(ctx, port, serial, func() bool { return t.Verify(i, port, serial) })
			} else {
				conn, err = connect(ctx, port, serial)
			}
			if err != nil {
				return err
			}
			k.conn = conn
		}
		err = k.conn.Send(ctx, ops)
		if !old || !errors.Is(err, ErrClosed) {
			break
		}
		k.drop()
	}
	if err != nil && !errors.Is(err, ErrNoField) {
		k.drop()
		return err
	}
	if k.idle != nil {
		k.idle.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(keepIdle, func() { k.expire(&timer) })
	k.idle = timer
	return err
}

// expire: nothing was typed for keepIdle. A timer that ran out just as something was typed waits for the lock, and is not
// the one that counts any more when it gets it.
func (k *kept) expire(timer **time.Timer) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.idle == *timer {
		k.drop()
	}
}

// Close ends the connection to instance i, so that a window can have the IME at once. Without one it does nothing.
func (t *Sessions) Close(i int) {
	if t == nil {
		return
	}
	k := t.at(i)
	k.mu.Lock()
	defer k.mu.Unlock()
	k.drop()
}
