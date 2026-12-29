package guestctl

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseRequest(t *testing.T) {
	const id = "0123456789abcdef"
	for _, verb := range []string{Status, Sync, Home, Shutdown} {
		if v, got, err := parseRequest(verb + " " + id); v != verb || got != id || err != nil {
			t.Errorf("%s: %q %q %v", verb, v, got, err)
		}
	}
	for _, line := range []string{"", Sync, Sync + " ", Sync + " 1", Sync + " " + id + " x", Sync + "  " + id, "RUN " + id,
		"sync " + id, Sync + " 0123456789abcde;", Shutdown + "; reboot " + id} {
		if v, _, err := parseRequest(line); v != "" || err == nil {
			t.Errorf("%q was accepted", line)
		}
	}
}

// guest answers one connection on a socket like QEMU's with what reply returns for each request.
func guest(t *testing.T, reply func(verb, id string) string) Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "ctl") // t.TempDir is too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	if err := Prepare(path); err != nil {
		t.Skipf("no Unix sockets here: %v", err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for in := bufio.NewScanner(conn); in.Scan(); {
			if verb, id, err := parseRequest(in.Text()); err == nil {
				conn.Write([]byte(reply(verb, id)))
			}
		}
	}()
	return Client{Path: path}
}

func TestCallSkipsAnswersToOthers(t *testing.T) {
	c := guest(t, func(verb, id string) string {
		return "f=1\nOK ffffffffffffffff boot=0\nEV " + id + " other\nOK " + id + " boot=1 ss=42\n"
	})
	r, err := c.Call(context.Background(), Status, 5*time.Second)
	if err != nil || r["boot"] != "1" || r["ss"] != "42" {
		t.Fatalf("%v %v", r, err)
	}
}

func TestCallFailures(t *testing.T) {
	c := guest(t, func(_, id string) string { return "ERR " + id + " failed\n" })
	if _, err := c.Call(context.Background(), Sync, 5*time.Second); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Errorf("ERR gave %v", err)
	}
	c = guest(t, func(_, _ string) string { return "" })
	started := time.Now()
	if _, err := c.Call(context.Background(), Sync, 200*time.Millisecond); err == nil || time.Since(started) > 3*time.Second {
		t.Errorf("a silent guest gave %v after %v", err, time.Since(started))
	}
	c = guest(t, func(_, _ string) string { return "" })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	started = time.Now()
	if _, err := c.Call(ctx, Sync, 30*time.Second); err == nil || time.Since(started) > 5*time.Second {
		t.Errorf("a canceled call gave %v after %v", err, time.Since(started))
	}
	for _, path := range []string{"", filepath.Join(t.TempDir(), "none")} {
		if _, err := (Client{Path: path}).Call(context.Background(), Status, time.Second); err == nil {
			t.Errorf("%q answered", path)
		}
	}
}

func TestShutdownHearsCrash(t *testing.T) {
	for _, crash := range []bool{false, true} {
		c := guest(t, func(_, id string) string {
			s := "OK " + id + " via=android\nEV ffffffffffffffff crashed\n"
			if crash {
				s += "EV " + id + " crashed\n"
			}
			return s
		})
		s, r, err := c.Shutdown(context.Background(), 5*time.Second)
		if err != nil || r["via"] != "android" {
			t.Fatalf("%v %v", r, err)
		}
		s.Close()
		if s.Crashed() != crash {
			t.Errorf("crashed = %v, want %v", s.Crashed(), crash)
		}
	}
}

func TestPrepareRemovesStaleSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	if len(path) >= maxSocketPath {
		t.Skip("long temporary folder")
	}
	if err := os.WriteFile(path, []byte("left behind"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Prepare(path); err != nil {
		t.Skipf("no Unix sockets here: %v", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("the socket is still there: %v", err)
	}
	if Prepare("") == nil || Prepare(filepath.Join(t.TempDir(), strings.Repeat("x", maxSocketPath))) == nil {
		t.Error("an unusable path was accepted")
	}
}

func TestSocketPath(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a, b := SocketPath("/x/Root", 0), SocketPath("/x/root/", 0)
	if a == "" || a != b || a == SocketPath("/x/Root", 1) || a == SocketPath("/x/other", 0) {
		t.Errorf("%q %q", a, b)
	}
	if name := filepath.Base(a); strings.ContainsAny(name, " ,") {
		t.Errorf("QEMU cannot take %q", name)
	}
	t.Setenv("LOCALAPPDATA", "")
	if SocketPath("/x", 0) != "" {
		t.Error("a socket without a folder")
	}
}
