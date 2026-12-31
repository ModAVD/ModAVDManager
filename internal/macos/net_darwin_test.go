//go:build darwin && cgo

package macos

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestStableTCPTable(t *testing.T) {
	for _, tc := range []struct {
		name    string
		problem error
		slow    bool
		calls   int
	}{
		{"burst", syscall.EAGAIN, false, 3},
		{"continuous", syscall.EAGAIN, false, 4},
		{"slow", syscall.EAGAIN, true, 1},
		{"bad table", syscall.EPROTO, false, 1},
		{"permission", syscall.EPERM, false, 1},
		{"allocation", syscall.ENOMEM, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				calls := 0
				rows, err := stableTCPTable(func() ([]darwinTCPListener, error) {
					calls++
					if tc.slow {
						time.Sleep(100 * time.Millisecond)
					}
					if tc.name == "burst" && calls == 3 {
						return []darwinTCPListener{{port: 21021}}, nil
					}
					return []darwinTCPListener{{port: 5037}}, fmt.Errorf("sysctl: %w", tc.problem)
				})
				if calls != tc.calls {
					t.Fatal(calls)
				}
				if tc.name == "continuous" && time.Since(started) != 21*time.Millisecond {
					t.Fatal("unexpected retry delays", time.Since(started))
				}
				if tc.name == "burst" {
					if err != nil || len(rows) != 1 || rows[0].port != 21021 {
						t.Fatal(rows, err)
					}
				} else if rows != nil || !errors.Is(err, tc.problem) {
					t.Fatal("used incomplete table", rows, err)
				}
			})
		})
	}
}

func TestTCPListenerUnion(t *testing.T) {
	const port = 21021
	row := darwinTCPListener{socket: 12, generation: 3, port: port}
	for _, tc := range []struct {
		name     string
		populate func(tcpOwners)
		want     uint32
	}{
		{"descriptor only", func(m tcpOwners) { m.observe(row, 12) }, 12},
		{"matching PCB", func(m tcpOwners) { m.observe(row, 0); m.observe(row, 12); m.observe(row, 12) }, 12},
		{"PCB only", func(m tcpOwners) { m.observe(row, 0) }, 0},
		{"shared", func(m tcpOwners) { m.observe(row, 12); m.observe(row, 13) }, 0},
		{"socket reuse", func(m tcpOwners) { m.observe(row, 0); next := row; next.generation++; m.observe(next, 12) }, 0},
		{"different owners", func(m tcpOwners) { m.observe(row, 12); next := row; next.socket++; m.observe(next, 13) }, 0},
		{"missing identity", func(m tcpOwners) { m.observe(darwinTCPListener{port: port}, 12) }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tcpOwners{}
			tc.populate(m)
			pid, occupied, err := m.listenerPID(port)
			if !occupied || pid != tc.want || (err != nil) != (tc.want == 0) {
				t.Fatal(pid, occupied, err)
			}
			if _, occupied, err = m.listenerPID(port + 1); occupied || err != nil {
				t.Fatal("unrelated port", err)
			}
		})
	}
}

func TestTCPStaleProcess(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	ports := map[int]bool{port: true}
	live, ok := FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("could not read own process identity")
	}
	// Model PID reuse without racing an actual exit. The socket stays readable.
	stale := live
	stale.Created++
	owners := tcpOwners{}
	if err := owners.observeProcess(stale, ports); err != nil {
		t.Fatal(err)
	}
	if len(owners) != 0 {
		t.Fatal("stale descriptors added a listener", owners)
	}
	if err := owners.observeProcess(live, ports); err != nil {
		t.Fatal(err)
	}
	if pid, up, err := owners.listenerPID(port); err != nil || !up || pid != live.PID {
		t.Fatal("live owner missing", pid, up, err)
	}
	// A PCB entry is independent evidence of occupancy even if the PID changed.
	snapshot := tcpOwners{}
	for row := range owners {
		snapshot.observe(row, 0)
	}
	if err := snapshot.observeProcess(stale, nil); err != nil {
		t.Fatal(err)
	}
	if pid, up, err := snapshot.listenerPID(port); err == nil || !up || pid != 0 {
		t.Fatal("unowned PCB must block adoption", pid, up, err)
	}
}

func TestAcceptedLoopbackIsConnectionSpecific(t *testing.T) {
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := net.Dial("tcp4", server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	socket, err := server.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	p, ok := FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("self")
	}
	port := server.Addr().(*net.TCPAddr).Port
	peer := client.LocalAddr().(*net.TCPAddr).Port
	if !AcceptedLoopback(p.PID, p.Created, port, peer) || AcceptedLoopback(p.PID, p.Created+1, port, peer) ||
		AcceptedLoopback(p.PID, p.Created, port, port) || AcceptedLoopback(p.PID, p.Created, port, 0) {
		t.Fatal("wrong endpoint identity")
	}
	socket.Close()
	if AcceptedLoopback(p.PID, p.Created, port, peer) {
		t.Fatal("accepted a listener after close")
	}
}
