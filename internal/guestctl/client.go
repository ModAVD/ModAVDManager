package guestctl

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// EnvSocket gives the engine and the window program the socket of their instance.
const EnvSocket = "MODAVD_CONTROL_SOCKET"

// maxSocketPath is what sockaddr_un holds, with the final NUL.
const maxSocketPath = 108

// SocketPath is the socket of instance i of the root at dir: in the user's own %LOCALAPPDATA%, whose permissions keep
// other users out wherever the root is. "" without that folder.
func SocketPath(dir string, i int) string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(dir))))
	return filepath.Join(base, "ModAVD", "control", fmt.Sprintf("%s-%d.sock", hex.EncodeToString(sum[:6]), i))
}

// Prepare makes sure that QEMU can listen on path: a QEMU that cannot does not start. It also removes the socket a
// killed QEMU left behind, so call it only while the instance is off.
func Prepare(path string) error {
	if path == "" {
		return errors.New("no folder for the socket")
	}
	if len(path) >= maxSocketPath {
		return fmt.Errorf("socket path too long (%d bytes)", len(path))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	err = l.Close() // removes the file
	if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return errors.Join(err, rerr)
	}
	return err
}

// Client talks to the guest of one instance. Each request has its own connection: QEMU serves one at a time, and the
// window and the engine want their turn too.
type Client struct{ Path string }

// Call sends verb and waits for the answer, all within timeout.
func (c Client) Call(ctx context.Context, verb string, timeout time.Duration) (Reply, error) {
	s, r, err := c.open(ctx, verb, timeout)
	if err != nil {
		return nil, err
	}
	s.Close()
	return r, nil
}

// Shutdown asks Android to power off. The session it returns stays connected to hear whether system_server crashed.
func (c Client) Shutdown(ctx context.Context, timeout time.Duration) (*Session, Reply, error) {
	s, r, err := c.open(ctx, Shutdown, timeout)
	if err != nil {
		return nil, nil, err
	}
	s.conn.SetDeadline(time.Time{})
	s.done = make(chan struct{})
	go s.listen()
	return s, r, nil
}

// Session is the connection of a shutdown under way.
type Session struct {
	conn    net.Conn
	r       *bufio.Reader
	id      string
	crashed atomic.Bool
	done    chan struct{}
}

func (s *Session) listen() {
	defer close(s.done)
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			return
		}
		if kind, _, what, ok := parseReply(strings.TrimSpace(line), s.id); ok && kind == "EV" && what == crashed {
			s.crashed.Store(true)
		}
	}
}

// Crashed: system_server ended before the shutdown was in init's hands. Final once QEMU has exited.
func (s *Session) Crashed() bool { return s.crashed.Load() }

// Close ends the session. After QEMU has exited it first reads what is left.
func (s *Session) Close() {
	if s.done != nil {
		select {
		case <-s.done:
		case <-time.After(200 * time.Millisecond):
		}
	}
	s.conn.Close()
}

func (c Client) open(ctx context.Context, verb string, timeout time.Duration) (*Session, Reply, error) {
	if c.Path == "" {
		return nil, nil, errors.New("no control socket")
	}
	if _, err := os.Lstat(c.Path); err != nil {
		return nil, nil, err // no such instance running, or one without the port
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(tctx, "unix", c.Path)
	if err != nil {
		return nil, nil, err
	}
	deadline, _ := tctx.Deadline()
	conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer stop()

	var raw [idLen / 2]byte
	rand.Read(raw[:])
	s := &Session{conn: conn, r: bufio.NewReaderSize(conn, 4*maxLine), id: hex.EncodeToString(raw[:])}
	// The line break in front ends what a client that went away may have left half written.
	if _, err := fmt.Fprintf(conn, "\n%s %s\n", verb, s.id); err != nil {
		conn.Close()
		return nil, nil, err
	}
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			conn.Close()
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return nil, nil, fmt.Errorf("%s: %w", verb, err)
		}
		kind, r, reason, ok := parseReply(strings.TrimSpace(line), s.id)
		if !ok {
			continue
		}
		switch kind {
		case "OK":
			return s, r, nil
		case "ERR":
			conn.Close()
			return nil, nil, fmt.Errorf("%s: %s", verb, reason)
		}
	}
}
