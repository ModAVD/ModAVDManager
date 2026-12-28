// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package adb

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// BinaryShell streams shell-v2 frames directly. On Windows adb.exe shell uses text-mode
// stdin/stdout even with -T, while exec-in/out do not report the remote exit status.
type BinaryShell struct {
	conn      net.Conn
	stop      func() bool
	remaining uint32
	stderr    string
	exited    bool
	exitCode  byte
	merged    bool // setup commands consume both streams in wire order
}

func privateADBPort(port int) bool { return port > 0 && port != 5037 && port <= 65535 }

func OpenBinaryShell(ctx context.Context, port int, serial, command string) (*BinaryShell, error) {
	return openService(ctx, port, serial, "shell,v2,raw:"+command)
}

// OpenLocalSocket connects to a socket in the guest's abstract namespace: what is read and written goes to whoever
// listens there. The caller has to find out who that is, and set its own deadlines.
func OpenLocalSocket(ctx context.Context, port int, serial, name string) (net.Conn, error) {
	s, err := openService(ctx, port, serial, "localabstract:"+name)
	if err != nil {
		return nil, err
	}
	s.conn.SetDeadline(time.Time{})
	return localSocket{s.conn, s.stop}, nil
}

type localSocket struct {
	net.Conn
	stop func() bool
}

func (s localSocket) Close() error { s.stop(); return s.Conn.Close() }

// openService asks the private adb server for a service of one local instance.
func openService(ctx context.Context, port int, serial, service string) (*BinaryShell, error) {
	s, err := selectTransport(ctx, port, serial)
	if err != nil {
		return nil, err
	}
	if err := s.request(service); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func selectTransport(ctx context.Context, port int, serial string) (*BinaryShell, error) {
	if !privateADBPort(port) {
		return nil, fmt.Errorf("invalid private adb port %d", port)
	}
	instance, emulator := strings.CutPrefix(serial, "emulator-")
	if !emulator {
		addr, tcpPort, err := net.SplitHostPort(serial)
		if err != nil || addr != "127.0.0.1" {
			return nil, fmt.Errorf("invalid adb endpoint %q", serial)
		}
		instance = tcpPort
	}
	devicePort, portErr := strconv.ParseUint(instance, 10, 16)
	if portErr != nil || devicePort == 0 {
		return nil, fmt.Errorf("invalid adb endpoint %q", serial)
	}
	c, err := dialPrivateADB(ctx, port)
	if err != nil {
		return nil, err
	}
	s := &BinaryShell{conn: c, stop: context.AfterFunc(ctx, func() { c.Close() })}
	if err := s.request("host:transport:" + serial); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func dialPrivateADB(ctx context.Context, port int) (*net.TCPConn, error) {
	if !privateADBPort(port) {
		return nil, fmt.Errorf("invalid private adb port %d", port)
	}
	dial := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dial.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	return conn.(*net.TCPConn), nil
}

// The caller sets its own deadline and decides whether a FAIL diagnostic
// is appropriate. The heartbeat never reads an arbitrary peer diagnostic.
func adbRequestStatus(conn io.ReadWriter, service string) (string, error) {
	if len(service) > 65535 {
		return "", fmt.Errorf("adb service too long")
	}
	if _, err := fmt.Fprintf(conn, "%04x%s", len(service), service); err != nil {
		return "", err
	}
	var status [4]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil {
		return "", err
	}
	return string(status[:]), nil
}

// Keep a complete transport refusal distinct from a shell or I/O error.
type transportFailure struct{ reason string }

func (e *transportFailure) Error() string { return "adb: " + e.reason }

func (s *BinaryShell) request(service string) error {
	s.conn.SetDeadline(time.Now().Add(10 * time.Second))
	status, err := adbRequestStatus(s.conn, service)
	if err != nil {
		return err
	}
	switch status {
	case "OKAY":
		return nil
	case "FAIL":
		reason, err := readHexPrefixed(s.conn)
		if err != nil {
			return err
		}
		if strings.HasPrefix(service, "host:transport:") {
			return &transportFailure{reason: reason}
		}
		return fmt.Errorf("adb: %s", reason)
	}
	return fmt.Errorf("adb: %q", status)
}

func (s *BinaryShell) Close() { s.stop(); s.conn.Close() }

func (s *BinaryShell) readFull(p []byte) error {
	_, err := io.ReadFull(s.conn, p)
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

func shellHeader(r io.Reader) (byte, uint32, error) {
	var h [5]byte
	_, err := io.ReadFull(r, h[:])
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return h[0], binary.LittleEndian.Uint32(h[1:]), err
}

func (s *BinaryShell) Read(p []byte) (int, error) {
	for !s.exited {
		if !s.merged {
			s.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		}
		if s.remaining != 0 {
			n, err := s.conn.Read(p[:min(len(p), int(s.remaining))])
			s.remaining -= uint32(n)
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return n, err
		}
		channel, n, err := shellHeader(s.conn)
		if err != nil {
			return 0, err
		}
		if n > 1<<20 {
			return 0, fmt.Errorf("adb shell frame: %d", n)
		}
		if s.merged && channel == 2 {
			channel = 1
		}
		switch channel {
		case 1:
			s.remaining = n
		case 2:
			msg := make([]byte, n)
			if err := s.readFull(msg); err != nil {
				return 0, err
			}
			s.stderr += string(msg)
			if len(s.stderr) > 1024 {
				s.stderr = s.stderr[len(s.stderr)-1024:]
			}
		case 3:
			if n != 1 {
				return 0, fmt.Errorf("adb shell exit frame: %d", n)
			}
			var b [1]byte
			if err := s.readFull(b[:]); err != nil {
				return 0, err
			}
			s.exited, s.exitCode = true, b[0]
			if !s.merged && b[0] != 0 {
				return 0, fmt.Errorf("adb shell exit %d: %s", b[0], s.stderr)
			}
		default:
			return 0, fmt.Errorf("adb shell frame type %d", channel)
		}
	}
	return 0, io.EOF
}

func (s *BinaryShell) frame(id byte, p []byte) error {
	var h [5]byte
	h[0] = id
	binary.LittleEndian.PutUint32(h[1:], uint32(len(p)))
	// A long upload can stay silent until extraction ends. Each write renews the read deadline too.
	if !s.merged {
		s.conn.SetDeadline(time.Now().Add(90 * time.Second))
	}
	b := net.Buffers{h[:], p}
	_, err := b.WriteTo(s.conn)
	return err
}

func (s *BinaryShell) Write(p []byte) (int, error) {
	done := 0
	for done < len(p) {
		n := min(len(p)-done, 32<<10)
		if err := s.frame(0, p[done:done+n]); err != nil {
			return done, err
		}
		done += n
	}
	return done, nil
}

// CloseInput sends EOF while the caller continues to read the command's final status.
func (s *BinaryShell) CloseInput() error { return s.frame(4, nil) }
