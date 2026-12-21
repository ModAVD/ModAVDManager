//go:build (darwin && cgo) || (linux && amd64)

package host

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
	"time"
)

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
