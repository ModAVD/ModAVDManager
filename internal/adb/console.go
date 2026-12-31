package adb

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/errs"
)

// defaultConsoleTimeout is AUTO-MAS console_command's default.
const defaultConsoleTimeout = 10 * time.Second

const consoleTokenFile = ".emulator_console_auth_token"

// ConsoleToken is the console auth token the emulator writes in the native user's home directory at first start,
// trimmed; "" when missing (then no auth line is sent).
func ConsoleToken() string {
	home := consoleHome()
	if home == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(home, consoleTokenFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Console sends one command to the emulator console on 127.0.0.1:port (the same as `adb emu`, but independent of the
// adb server) and returns its output without the final OK line. Protocol: read until a line "OK" (banner), send
// "auth <token>\r\n" when there is a token and read until OK, send "<command>\r\n", read until "OK" (success) or a
// line starting "KO" (failure, the KO line is part of the error), then "quit\r\n" best effort. The whole exchange is
// bounded by timeout. Errors are errs.Internal with "控制台 ..." messages like AUTO-MAS console_command.
//
// The console matters because the private server forgets the emulator when it restarts (it registers only once),
// and then `adb emu` cannot reach it any more; the console stays. timeout <= 0 means 10 s. A canceled ctx gives
// errs.Canceled.
func Console(ctx context.Context, port int, command string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = defaultConsoleTimeout
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	timedOut := func(err error) error {
		return errs.Wrap(errs.Internal, err, fmt.Sprintf("控制台 %d 命令 %s 超时", port, pyRepr(command)))
	}
	ioFailed := func(err error) error {
		if ctx.Err() != nil {
			return canceled(ctx)
		}
		if tctx.Err() != nil || isTimeout(err) {
			return timedOut(err)
		}
		return errs.Wrap(errs.Internal, err, fmt.Sprintf("连不上控制台 %d: %v", port, err))
	}

	var d net.Dialer
	conn, err := d.DialContext(tctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return "", ioFailed(err)
	}
	defer conn.Close()
	deadline, _ := tctx.Deadline()
	conn.SetDeadline(deadline)
	// wake a blocked read or write at once when the caller cancels
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer stop()

	s := consoleSession{w: conn, r: bufio.NewReader(conn)}
	if err := s.greet(port, ioFailed); err != nil {
		return "", err
	}
	if err := s.send(command); err != nil {
		return "", ioFailed(err)
	}
	ok, text, err := s.readUntilStatus()
	if err != nil {
		return "", ioFailed(err)
	}
	if !ok {
		return "", errs.Newf(errs.Internal, "控制台命令 %s 失败: %s", pyRepr(command), text)
	}
	s.send("quit") // best effort; the console closes the connection on it
	return text, nil
}

type consoleSession struct {
	w io.Writer
	r *bufio.Reader
}

// greet waits for the banner and gives the token when there is one.
func (s consoleSession) greet(port int, ioFailed func(error) error) error {
	return s.authenticate(port, ioFailed, nil)
}

func (s consoleSession) authenticate(port int, ioFailed func(error) error, isolated func() ([]byte, error)) error {
	ok, text, err := s.readUntilStatus()
	if err != nil {
		return ioFailed(err)
	}
	if !ok {
		return errs.Newf(errs.Internal, "控制台 %d 没有就绪: %s", port, text)
	}
	if isolated != nil {
		data, err := isolated()
		if err != nil || len(data) == 0 {
			return nextIdentityError()
		}
		defer clear(data)
		line := append(make([]byte, 0, 7+len(data)), "auth "...)
		line = append(line, data...)
		line = append(line, '\r', '\n')
		defer clear(line)
		if n, err := s.w.Write(line); err != nil || n != len(line) {
			return nextIdentityError()
		}
		if ok, _, err := s.readUntilStatus(); err != nil || !ok {
			return nextIdentityError()
		}
		return nil
	}
	token := ConsoleToken()
	if token == "" {
		return nil
	}
	if err := s.send("auth " + token); err != nil {
		return ioFailed(err)
	}
	if ok, text, err = s.readUntilStatus(); err != nil {
		return ioFailed(err)
	}
	if !ok {
		return errs.Newf(errs.Internal, "控制台 %d 鉴权失败: %s", port, text)
	}
	return nil
}

// ConsoleConn is a console connection for many commands in a row. It is for one goroutine at a time.
type ConsoleConn struct {
	conn net.Conn
	s    consoleSession
	port int
}

// OpenConsole connects as Console does, within timeout.
func OpenConsole(ctx context.Context, port int, timeout time.Duration) (*ConsoleConn, error) {
	return openConsole(ctx, port, timeout, nil)
}

func openConsole(ctx context.Context, port int, timeout time.Duration, token func(net.Conn) ([]byte, error)) (*ConsoleConn, error) {
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	c := &ConsoleConn{conn: conn, port: port}
	if err != nil {
		return nil, c.failed(err)
	}
	conn.SetDeadline(time.Now().Add(timeout))
	c.s = consoleSession{w: conn, r: bufio.NewReader(conn)}
	var isolated func() ([]byte, error)
	if token != nil {
		isolated = func() ([]byte, error) { return token(conn) }
	}
	if err := c.s.authenticate(port, c.failed, isolated); err != nil {
		conn.Close()
		return nil, err
	}
	return c, nil
}

func (c *ConsoleConn) failed(err error) error {
	return errs.Wrap(errs.Internal, err, fmt.Sprintf("连不上控制台 %d: %v", c.port, err))
}

// Command sends one command and waits for its OK, within timeout. After an error the connection is of no more use. The
// command is in no error.
func (c *ConsoleConn) Command(command string, timeout time.Duration) error {
	c.conn.SetDeadline(time.Now().Add(timeout))
	if err := c.s.send(command); err != nil {
		return c.failed(err)
	}
	ok, text, err := c.s.readUntilStatus()
	if err != nil {
		return c.failed(err)
	}
	if !ok {
		return errs.Newf(errs.Internal, "控制台 %d 拒绝了命令: %s", c.port, text)
	}
	return nil
}

func (c *ConsoleConn) Close() error {
	c.conn.SetDeadline(time.Now().Add(time.Second))
	c.s.send("quit") // best effort
	return c.conn.Close()
}
func (s consoleSession) send(line string) error {
	_, err := io.WriteString(s.w, line+"\r\n")
	return err
}

// readUntilStatus reads lines until "OK" (ok) or a line starting "KO" (kept in text) or the end of the connection
// (not ok). err is set only for other read errors (deadline, reset), like AUTO-MAS where those raise.
func (s consoleSession) readUntilStatus() (ok bool, text string, err error) {
	var lines []string
	for {
		raw, rerr := s.r.ReadString('\n')
		if raw != "" {
			line := strings.TrimRight(utf8Replace(raw), "\r\n")
			switch {
			case line == "OK":
				return true, strings.Join(lines, "\n"), nil
			case strings.HasPrefix(line, "KO"):
				lines = append(lines, line)
				return false, strings.Join(lines, "\n"), nil
			}
			lines = append(lines, line)
		}
		if rerr == io.EOF {
			return false, strings.Join(lines, "\n"), nil
		}
		if rerr != nil {
			return false, strings.Join(lines, "\n"), rerr
		}
	}
}

// pyRepr quotes s like Python repr() of a str, so messages read like AUTO-MAS's f"{command!r}" ('kill').
func pyRepr(s string) string {
	q := '\''
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		q = '"'
	}
	var b strings.Builder
	b.WriteRune(q)
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == q:
			b.WriteRune('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteRune(q)
	return b.String()
}
