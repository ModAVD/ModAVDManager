package report

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// fakeAdb is an adb server on 127.0.0.1 that answers the host protocol from a scenario's adb data: host:devices,
// host-serial:<serial>:features, host:transport:<serial> and then shell: (stdout and stderr merged),
// shell,v2[,raw]: (the shell protocol's packets with the exit code) or exec: (raw bytes).
type fakeAdb struct {
	ln   net.Listener
	data scenarioAdb

	mu       sync.Mutex
	requests []string
	conns    int
}

func startFakeAdb(t *testing.T, data scenarioAdb) *fakeAdb {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// Keep each conflicting port bound so the OS cannot return it again.
	for fakeAdbPortBlocked(ln.Addr().(*net.TCPAddr).Port) {
		held := ln
		t.Cleanup(func() { held.Close() })
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeAdb{ln: ln, data: data}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns++
			f.mu.Unlock()
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeAdb) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

// inFakeReservedRange: the port is in the range fakeNetshOut reserves.
func inFakeReservedRange(port int) bool { return port >= 50000 && port <= 50059 }

var fakeInstancePorts = root.PortPlan{Base: root.DefaultPortBase}.InstancePorts()

// Besides fakeNetshOut's reservations and the scenarios' fixed adb server
// on 5037, scriptPort rejects the default plan's console, adb and gRPC ports.
func fakeAdbPortBlocked(port int) bool {
	return port == 5037 || inFakeReservedRange(port) || fakeInstancePorts[port]
}

func TestFakeAdbPortBlocked(t *testing.T) {
	for _, tc := range []struct {
		port int
		want bool
	}{
		{1024, false}, {5036, false}, {5037, true}, {5038, false},
		{49999, false}, {50000, true}, {50059, true}, {50060, false}, {65535, false},
	} {
		if got := fakeAdbPortBlocked(tc.port); got != tc.want {
			t.Errorf("fakeAdbPortBlocked(%d) = %v, want %v", tc.port, got, tc.want)
		}
	}
}

func TestFakeAdbInstancePorts(t *testing.T) {
	// Check all three ports of each valid instance, the unused gaps
	// (including index 5), and both edges against the report's port check.
	plan := root.PortPlan{Base: root.DefaultPortBase}
	blocked := 0
	for port := plan.Base - 1; port <= plan.Last()+1; port++ {
		_, allowed := scriptPort(plan, jsonord.NewInt(int64(port)))
		got := fakeAdbPortBlocked(port)
		if got == allowed {
			t.Errorf("fakeAdbPortBlocked(%d) = %v, want %v", port, got, !allowed)
		}
		if got {
			blocked++
		}
	}
	if blocked != 27 {
		t.Errorf("blocked %d default instance ports, want 27", blocked)
	}
}

func (f *fakeAdb) seen() (int, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conns, append([]string(nil), f.requests...)
}

func readRequest(c net.Conn) (string, error) {
	h := make([]byte, 4)
	if _, err := io.ReadFull(c, h); err != nil {
		return "", err
	}
	n, err := strconv.ParseUint(string(h), 16, 16)
	if err != nil {
		return "", err
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(c, b); err != nil {
		return "", err
	}
	return string(b), nil
}

func okay(c net.Conn, payload *string) {
	io.WriteString(c, "OKAY")
	if payload != nil {
		fmt.Fprintf(c, "%04x%s", len(*payload), *payload)
	}
}

func fail(c net.Conn, msg string) { fmt.Fprintf(c, "FAIL%04x%s", len(msg), msg) }

func (f *fakeAdb) serve(c net.Conn) {
	defer c.Close()
	req, err := readRequest(c)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	switch {
	case req == "host:devices":
		okay(c, &f.data.Devices)
	case strings.HasPrefix(req, "host-serial:") && strings.HasSuffix(req, ":features"):
		serial := strings.TrimSuffix(strings.TrimPrefix(req, "host-serial:"), ":features")
		s, ok := f.data.Serials[serial]
		if !ok {
			fail(c, "device '"+serial+"' not found")
			return
		}
		okay(c, &s.Features)
	case strings.HasPrefix(req, "host:transport:"):
		serial := strings.TrimPrefix(req, "host:transport:")
		s, ok := f.data.Serials[serial]
		if !ok {
			fail(c, "device '"+serial+"' not found")
			return
		}
		okay(c, nil)
		svc, err := readRequest(c)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.requests = append(f.requests, serial+" "+svc)
		f.mu.Unlock()
		f.device(c, s, svc)
	default:
		fail(c, "unknown host service")
	}
}

func (f *fakeAdb) device(c net.Conn, s scenarioSerial, svc string) {
	switch {
	case strings.HasPrefix(svc, "exec:"):
		okay(c, nil)
		if e, ok := s.Exec[strings.TrimPrefix(svc, "exec:")]; ok {
			b, _ := base64.StdEncoding.DecodeString(e.B64)
			c.Write(b)
		}
	case strings.HasPrefix(svc, "shell,v2,raw:"), strings.HasPrefix(svc, "shell,v2:"):
		_, cmd, _ := strings.Cut(svc, ":")
		okay(c, nil)
		r := s.Shell[cmd]
		if r.Hang {
			io.Copy(io.Discard, c)
			return
		}
		packet := func(id byte, data []byte) {
			var h [5]byte
			h[0] = id
			binary.LittleEndian.PutUint32(h[1:], uint32(len(data)))
			c.Write(append(h[:], data...))
		}
		if r.Out != "" {
			packet(1, []byte(r.Out))
		}
		if r.Err != "" {
			packet(2, []byte(r.Err))
		}
		code := 0
		if r.Exit != nil {
			code = *r.Exit
		}
		packet(3, []byte{byte(code)})
	case strings.HasPrefix(svc, "shell:"):
		okay(c, nil)
		r := s.Shell[strings.TrimPrefix(svc, "shell:")]
		var b bytes.Buffer
		b.WriteString(r.Out)
		b.WriteString(r.Err)
		c.Write(b.Bytes())
	default:
		fail(c, "unknown service "+svc)
	}
}

// guardDials lets dialAdb reach only the given ports (the fake servers) for the rest of the test and records every
// port it was asked for: a test never connects to a real adb server of this computer.
func guardDials(t *testing.T, allowed ...int) *[]string {
	t.Helper()
	var mu sync.Mutex
	var dialed []string
	old := dialTCP
	dialTCP = func(ctx context.Context, addr string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, addr)
		mu.Unlock()
		for _, p := range allowed {
			if addr == "127.0.0.1:"+strconv.Itoa(p) {
				return old(ctx, addr)
			}
		}
		return nil, fmt.Errorf("test: no dialing %s", addr)
	}
	t.Cleanup(func() { dialTCP = old })
	return &dialed
}
