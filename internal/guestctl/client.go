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
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// EnvSocket gives the engine and the window program the socket of their instance.
const EnvSocket = "MODAVD_CONTROL_SOCKET"

// maxSocketPath is what sockaddr_un holds, with the final NUL.
const maxSocketPath = 108

// sockets are where the socket of instance i of the root at dir can be, best first: in the root, or, when that path is
// too long for a socket or its drive has none (exFAT), in the user's %LOCALAPPDATA%.
func sockets(dir string, i int) []string {
	paths := []string{filepath.Join(dir, "runtime", "next", "ctl", fmt.Sprintf("%d.sock", i))}
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(dir))))
		paths = append(paths, filepath.Join(base, "ModAVD", "ctl", fmt.Sprintf("%s-%d.sock", hex.EncodeToString(sum[:6]), i)))
	}
	return slices.DeleteFunc(paths, func(p string) bool { return len(p) >= maxSocketPath })
}

// Find returns the socket of a running instance, "" when it has none.
func Find(dir string, i int) string {
	for _, path := range sockets(dir, i) {
		if _, err := os.Lstat(path); err == nil {
			return path
		}
	}
	return ""
}

// Expect returns where the socket of an instance is, or will most likely be once QEMU has made it.
func Expect(dir string, i int) string {
	if path := Find(dir, i); path != "" {
		return path
	}
	if paths := sockets(dir, i); len(paths) > 0 {
		return paths[0]
	}
	return ""
}

// Clear removes what a killed QEMU left behind, before the next start.
func Clear(dir string, i int) {
	for _, path := range sockets(dir, i) {
		_ = os.Remove(path)
	}
}

// Prepare picks the socket for the next start of an instance that is off. It proves that one can be listened on and
// connected to there: a QEMU that cannot listen does not start, and in a folder that Windows redirects (AppData of a
// packaged app) nobody could connect.
func Prepare(dir string, i int) (string, error) {
	Clear(dir, i)
	paths := sockets(dir, i)
	err := errors.New("the path is too long for a socket")
	for _, path := range paths {
		if err = try(path); err == nil {
			return path, nil
		}
	}
	return "", err
}

func try(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Whoever may write to the file may connect.
	if err := private(filepath.Dir(path)); err != nil {
		return err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		conn.Close()
	}
	l.Close() // removes the file
	if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return errors.Join(err, rerr)
	}
	return err
}

// Conn is a connection to the guest of one instance. QEMU serves one at a time, and the window and the engine want their
// turn too, so it is for one operation. Its requests go out one after the other.
type Conn struct {
	conn    net.Conn
	r       *bufio.Reader
	id      string // of the last request
	crashed atomic.Bool
	done    chan struct{}
}

// Dial connects to the socket Find has returned. It says nothing yet about whether the guest answers.
func Dial(ctx context.Context, path string) (*Conn, error) {
	if path == "" {
		return nil, errors.New("no control socket")
	}
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	// The line break ends what a client that went away may have left half written.
	if _, err := conn.Write([]byte("\n")); err != nil {
		conn.Close()
		return nil, err
	}
	return &Conn{conn: conn, r: bufio.NewReaderSize(conn, 4*maxLine)}, nil
}

func newID() string {
	var raw [idLen / 2]byte
	rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// Call sends verb and waits for the answer, all within timeout. An answer that comes later does no harm.
func (c *Conn) Call(ctx context.Context, verb string, timeout time.Duration) (Reply, error) {
	if c.done != nil {
		return nil, errors.New("the guest is shutting down")
	}
	c.conn.SetDeadline(time.Now().Add(timeout))
	stop := context.AfterFunc(ctx, func() { c.conn.SetDeadline(time.Now()) })
	defer stop()
	c.id = newID()
	if _, err := fmt.Fprintf(c.conn, "%s %s\n", verb, c.id); err != nil {
		return nil, err
	}
	for {
		line, err := c.r.ReadString('\n')
		if err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return nil, fmt.Errorf("%s: %w", verb, err)
		}
		switch kind, r, reason, ok := parseReply(strings.TrimSpace(line), c.id); {
		case ok && kind == "OK":
			return r, nil
		case ok && kind == "ERR":
			if reason == ErrUnknown.Error() {
				return nil, fmt.Errorf("%s: %w", verb, ErrUnknown)
			}
			return nil, fmt.Errorf("%s: %s", verb, reason)
		}
	}
}

// Shutdown asks Android to power off. The connection then only listens for a crash of Android's framework.
func (c *Conn) Shutdown(ctx context.Context, timeout time.Duration) (Reply, error) {
	r, err := c.Call(ctx, Shutdown, timeout)
	if err != nil {
		return nil, err
	}
	c.conn.SetDeadline(time.Time{})
	c.done = make(chan struct{})
	go func() {
		defer close(c.done)
		for {
			line, err := c.r.ReadString('\n')
			if err != nil {
				return
			}
			if kind, _, what, ok := parseReply(strings.TrimSpace(line), c.id); ok && kind == "EV" && what == crashed {
				c.crashed.Store(true)
			}
		}
	}()
	return r, nil
}

// Crashed: the framework was gone before the shutdown was in init's hands. Ask after QEMU has exited; it waits for what
// is still to be read then.
func (c *Conn) Crashed() bool {
	if c.done != nil {
		select {
		case <-c.done:
		case <-time.After(200 * time.Millisecond):
		}
	}
	return c.crashed.Load()
}

func (c *Conn) Close() { c.conn.Close() }
