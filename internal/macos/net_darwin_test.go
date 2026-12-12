//go:build darwin && cgo

package macos

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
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

func TestBusyPortsAndRelease(t *testing.T) {
	if busy, err := BusyPorts(nil); err != nil || len(busy) != 0 {
		t.Fatal(busy, err)
	}
	for _, network := range []string{"tcp4", "tcp6"} {
		t.Run(network, func(t *testing.T) {
			address := "127.0.0.1:0"
			if network == "tcp6" {
				address = "[::1]:0"
			}
			ln, err := net.Listen(network, address)
			if err != nil {
				if network == "tcp6" && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL)) {
					t.Skipf("no IPv6 loopback: %v", err)
				}
				t.Fatal(err)
			}
			defer ln.Close()
			port := ln.Addr().(*net.TCPAddr).Port
			pid := uint32(os.Getpid())
			if got, ok, err := ListenerPID(port); err != nil || !ok || got != pid {
				t.Fatal(port, got, ok, err)
			}
			if all, err := Listeners(); err != nil || !slices.Contains(all, Listener{Port: port, PID: pid}) {
				t.Fatal("missing listener", port, err)
			}
			if busy, err := BusyPorts([]int{port, port}); err != nil || !slices.Equal(busy, []int{port}) {
				t.Fatal(port, busy, err)
			}
			if err := ln.Close(); err != nil {
				t.Fatal(err)
			}
			if got, ok, err := ListenerPID(port); err != nil || ok || got != 0 {
				t.Fatal("closed listener", port, got, ok, err)
			}
			if busy, err := BusyPorts([]int{port}); err != nil || len(busy) != 0 {
				t.Fatal("closed port", port, busy, err)
			}
		})
	}
}

// Create a socket after the child starts, so neither the descriptor nor
// the initial bind belongs to the querying process.
func TestTCPChildListener(t *testing.T) {
	const child = "MODAVD_TEST_CHILD_LISTENER"
	if os.Getenv(child) == "1" {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		fmt.Println(listener.Addr().(*net.TCPAddr).Port)
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestTCPChildListener$")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), child+"=1")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		input.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
		if t.Failed() && stderr.Len() != 0 {
			t.Logf("child stderr: %s", stderr.String())
		}
	}()
	var port int
	if _, err := fmt.Fscanln(bufio.NewReader(output), &port); err != nil || port < 1 {
		t.Fatal(port, err)
	}
	want := uint32(cmd.Process.Pid)
	if pid, ok, err := ListenerPID(port); err != nil || !ok || pid != want {
		t.Fatal(port, pid, ok, err)
	}
	if ports, err := BusyPorts([]int{port, port}); err != nil || !slices.Equal(ports, []int{port}) {
		t.Fatal(port, ports, err)
	}
	all, err := Listeners()
	if err != nil || !slices.ContainsFunc(all, func(l Listener) bool { return l.Port == port && l.PID == want }) {
		t.Fatal("child absent from listeners", err)
	}
}
