package guestime

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"time"

	"modavd/internal/typing"
)

// ErrClosed: the connection had ended before anything was sent, so the same input can go over a new one.
var ErrClosed = errors.New("实例输入法的连接已断开")

const (
	// focusWait: a tap on a field and the first letter can come so close that Android has not moved the focus yet.
	focusWait = 400 * time.Millisecond
	// A key goes through the app's event queue once more than text does, so text sent right behind it would get in first.
	// The IME reports where the cursor is when it has moved: that, and then nothing for keyQuiet, means the keys are done.
	// An app that reports none gets keyWait.
	keyWait  = 200 * time.Millisecond
	keyQuiet = 30 * time.Millisecond
)

// Session is a connection to the host IME that stays open while somebody types. The IME takes one connection at a time
// and the emulator's window needs it too, so whoever has a Session closes it as soon as the typing is over.
type Session struct {
	conn   net.Conn
	cancel context.CancelFunc
	done   chan struct{} // closed when the connection has ended

	send sync.Mutex // one batch after the other

	mu      sync.Mutex
	focused bool
	changed chan struct{} // closed, and replaced, when focused changes
	sentAt  time.Time
	keyAt   time.Time     // when a key was sent last, zero when its effect is known to be there
	movedAt time.Time     // when the cursor was reported last
	moved   chan struct{} // closed, and replaced, when it is
}

// Open connects to the host IME. ctx is only for connecting: the Session outlives it.
func Open(ctx context.Context, port int, serial string) (*Session, error) {
	return openSession(ctx, port, serial, nil)
}

func openSession(ctx context.Context, port int, serial string, verify func() bool) (*Session, error) {
	life, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, cancel)
	conn, focused, err := open(life, port, serial, verify)
	if !stop() && err == nil {
		conn.Close()
		err = ctx.Err()
	}
	if err != nil {
		cancel()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	s := &Session{conn: conn, cancel: cancel, done: make(chan struct{}), focused: focused, changed: make(chan struct{}), moved: make(chan struct{})}
	go s.read()
	return s, nil
}

func (s *Session) read() {
	defer close(s.done)
	defer s.conn.Close()
	for {
		kind, body, err := readFrame(s.conn)
		if err != nil {
			return
		}
		if kind == 'R' {
			s.mu.Lock()
			s.movedAt = time.Now()
			close(s.moved)
			s.moved = make(chan struct{})
			s.mu.Unlock()
		}
		if kind != 'F' || len(body) < 9 {
			continue
		}
		s.mu.Lock()
		if on := body[0] == 1; on != s.focused {
			s.focused = on
			close(s.changed)
			s.changed = make(chan struct{})
		}
		s.mu.Unlock()
	}
}

// Alive: the IME has not ended the connection.
func (s *Session) Alive() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

// Send types ops in their order. ErrNoField and ErrClosed mean that nothing was sent; after any other error a part of it
// may have arrived, so the caller must not send it again. No error contains the text.
func (s *Session) Send(ctx context.Context, ops []typing.Op) error {
	parts, err := frames(ops)
	if err != nil {
		return err
	}
	s.send.Lock()
	defer s.send.Unlock()
	if err := s.waitFocus(ctx); err != nil {
		return err
	}
	for _, p := range parts {
		if !p.keys {
			s.waitKeys()
		}
		s.conn.SetWriteDeadline(time.Now().Add(imeStep))
		_, err := s.conn.Write(p.bytes)
		now := time.Now()
		s.mu.Lock()
		s.sentAt = now
		if p.keys {
			s.keyAt = now
		}
		s.mu.Unlock()
		if err != nil {
			s.conn.Close() // half a frame may be on its way: nothing can follow it
			return err
		}
	}
	return nil
}

// waitKeys waits until the keys sent before have done what they do.
func (s *Session) waitKeys() {
	for {
		s.mu.Lock()
		if s.keyAt.IsZero() {
			s.mu.Unlock()
			return
		}
		until, moved := s.keyAt.Add(keyWait), s.moved
		if s.movedAt.After(s.keyAt) {
			until = s.movedAt.Add(keyQuiet)
		}
		rest := time.Until(until)
		if rest <= 0 {
			s.keyAt = time.Time{}
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		select {
		case <-moved:
		case <-s.done:
			return
		case <-time.After(rest):
		}
	}
}
func (s *Session) waitFocus(ctx context.Context) error {
	late := time.NewTimer(focusWait)
	defer late.Stop()
	for {
		if !s.Alive() {
			return ErrClosed
		}
		s.mu.Lock()
		focused, changed := s.focused, s.changed
		s.mu.Unlock()
		if focused {
			return nil
		}
		select {
		case <-changed:
		case <-s.done:
		case <-late.C:
			return ErrNoField
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Close ends the connection. What was sent last gets the time the IME needs for it (imeSettle).
func (s *Session) Close() {
	s.send.Lock()
	defer s.send.Unlock()
	s.mu.Lock()
	rest := imeSettle - time.Since(s.sentAt)
	s.mu.Unlock()
	if rest > 0 && s.Alive() {
		select {
		case <-s.done:
		case <-time.After(rest):
		}
	}
	s.conn.Close()
	s.cancel()
	<-s.done
}

// part is some steps in a row that go out together: only keys, or none.
type part struct {
	keys  bool
	bytes []byte
}

// frames turns ops into what goes over the wire, or refuses all of them.
func frames(ops []typing.Op) ([]part, error) {
	if err := typing.Check(ops); err != nil {
		return nil, err
	}
	var parts []part
	add := func(keys bool, frame []byte) {
		if len(parts) == 0 || parts[len(parts)-1].keys != keys {
			parts = append(parts, part{keys: keys})
		}
		p := &parts[len(parts)-1]
		p.bytes = append(p.bytes, frame...)
	}
	for _, op := range ops {
		switch {
		case op.Text != "":
			add(false, imeFrame('C', []byte(op.Text)))
		case op.Back > 0:
			add(false, imeFrame('D', binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, uint32(op.Back)), 0)))
		default:
			code, _ := typing.KeyCode(op.Key)
			body := binary.LittleEndian.AppendUint32(nil, code)
			body = append(binary.LittleEndian.AppendUint32(body, 0), 2) // no modifiers; pressed and released
			for range max(1, op.Times) {
				add(true, imeFrame('K', body))
			}
		}
	}
	return parts, nil
}
