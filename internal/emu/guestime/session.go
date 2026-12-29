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
}

// Open connects to the host IME. ctx is only for connecting: the Session outlives it.
func Open(ctx context.Context, port int, serial string) (*Session, error) {
	life, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, cancel)
	conn, focused, err := open(life, port, serial)
	if !stop() && err == nil {
		conn.Close()
		err = ctx.Err()
	}
	if err != nil {
		cancel()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	s := &Session{conn: conn, cancel: cancel, done: make(chan struct{}), focused: focused, changed: make(chan struct{})}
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
	out, err := frames(ops)
	if err != nil {
		return err
	}
	s.send.Lock()
	defer s.send.Unlock()
	if err := s.waitFocus(ctx); err != nil {
		return err
	}
	s.conn.SetWriteDeadline(time.Now().Add(imeStep))
	_, err = s.conn.Write(out)
	s.mu.Lock()
	s.sentAt = time.Now()
	s.mu.Unlock()
	if err != nil {
		s.conn.Close() // half a frame may be on its way: nothing can follow it
	}
	return err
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

// frames turns ops into what goes over the wire, or refuses all of them.
func frames(ops []typing.Op) ([]byte, error) {
	if err := typing.Check(ops); err != nil {
		return nil, err
	}
	var out []byte
	for _, op := range ops {
		if op.Text != "" {
			out = append(out, imeFrame('C', []byte(op.Text))...)
			continue
		}
		code, _ := typing.KeyCode(op.Key)
		body := binary.LittleEndian.AppendUint32(nil, code)
		body = append(binary.LittleEndian.AppendUint32(body, 0), 2) // no modifiers; pressed and released
		for range max(1, op.Times) {
			out = append(out, imeFrame('K', body)...)
		}
	}
	return out, nil
}
