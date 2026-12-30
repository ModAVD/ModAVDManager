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
	for _, verb := range []string{Status, Sync, Home, Shutdown, AfterBoot} {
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
func guest(t *testing.T, reply func(verb, id string) string) *Conn {
	t.Helper()
	dir, err := os.MkdirTemp("", "ctl") // t.TempDir is too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	if err := try(path); err != nil {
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
	c, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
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

func TestLateAnswerIsNotTheNextOne(t *testing.T) {
	late := ""
	c := guest(t, func(verb, id string) string {
		if verb == Sync {
			late = "OK " + id + "\n"
			return ""
		}
		return late + "OK " + id + " boot=1\n"
	})
	if _, err := c.Call(context.Background(), Sync, 100*time.Millisecond); err == nil {
		t.Error("no answer was taken for one")
	}
	if r, err := c.Call(context.Background(), Status, 5*time.Second); err != nil || r["boot"] != "1" {
		t.Errorf("%v %v", r, err)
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
		if _, err := Dial(context.Background(), path); err == nil {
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
		r, err := c.Shutdown(context.Background(), 5*time.Second)
		if err != nil || r["via"] != "android" {
			t.Fatalf("%v %v", r, err)
		}
		if got := c.Crashed(); got != crash {
			t.Errorf("crashed = %v, want %v", got, crash)
		}
		if _, err := c.Call(context.Background(), Status, time.Second); err == nil {
			t.Error("a request after the shutdown was accepted")
		}
	}
}

func TestPrepareAndFind(t *testing.T) {
	dir, err := os.MkdirTemp("", "ctl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("LOCALAPPDATA", "")
	if Find(dir, 4) != "" {
		t.Error("found a socket in an empty root")
	}
	path, err := Prepare(dir, 4)
	if err != nil {
		t.Skipf("no Unix sockets here: %v", err)
	}
	if name := filepath.Base(path); name != "4.sock" || filepath.Dir(path) != filepath.Join(dir, "runtime", "next", "ctl") {
		t.Errorf("socket at %s", path)
	}
	if Find(dir, 4) != "" {
		t.Error("the trial socket is still there")
	}
	if err := os.WriteFile(path, []byte("left behind"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Find(dir, 4) != path || Find(dir, 5) != "" || Expect(dir, 4) != path || filepath.Base(Expect(dir, 5)) != "5.sock" {
		t.Error("the socket was not found")
	}
	if again, err := Prepare(dir, 4); err != nil || again != path || Find(dir, 4) != "" {
		t.Errorf("a leftover got in the way: %q %v", again, err)
	}
}

func TestSocketsOfLongRoot(t *testing.T) {
	t.Setenv("LOCALAPPDATA", "local")
	long := filepath.Join("x", strings.Repeat("y", maxSocketPath))
	got := sockets(long, 3)
	if len(got) != 1 || !strings.HasPrefix(got[0], "local") || strings.ContainsAny(filepath.Base(got[0]), " ,") {
		t.Fatalf("%q", got)
	}
	if other := sockets(long+"z", 3); other[0] == got[0] {
		t.Error("two roots share a socket")
	}
	t.Setenv("LOCALAPPDATA", "")
	if _, err := Prepare(long, 3); err == nil {
		t.Error("a path that is too long was accepted")
	}
}

func TestState(t *testing.T) {
	const id, boot = "0123456789abcdef", "3f1c1a52-0c0f-4e58-9a63-0d6a4a1f7d11"
	for _, c := range []struct {
		answer string
		want   State
		up     bool
		gone   bool
	}{
		{"boot=1 ss=42 down=0 bootid=" + boot, State{Booted: true, Framework: true, Known: true, BootID: boot}, true, false},
		{"boot=1 ss=42 down=1 bootid=" + boot, State{Booted: true, Framework: true, Down: true, Known: true, BootID: boot}, false, false},
		{"boot=0 ss=0 down=0 bootid=" + boot, State{Known: true, BootID: boot}, false, false},
		{"boot=1 ss=0 down=0 bootid=" + boot, State{Booted: true, Known: true, BootID: boot}, false, true}, // the framework crashed
		{"boot=1 ss=0 down=1", State{Booted: true, Down: true, Known: true}, false, false},
		{"boot=1 ss=42", State{Booted: true, Framework: true}, false, false}, // a guest of an older modavd
		{"boot=1 ss=42 bootid=" + boot, State{Booted: true, Framework: true, BootID: boot}, false, false},
		{"boot=1 ss=42 down=2 more=x", State{Booted: true, Framework: true, Down: true, Known: true}, false, false},
		{"", State{}, false, false},
	} {
		_, r, _, ok := parseReply("OK "+id+" "+c.answer, id)
		if got := r.State(); !ok || got != c.want || got.Up() != c.up || got.Crashed() != c.gone {
			t.Errorf("%q: %+v up %v crashed %v", c.answer, got, got.Up(), got.Crashed())
		}
	}
	if got := Reply(nil).State(); got != (State{}) {
		t.Errorf("no answer: %+v", got)
	}
}

func TestParseProperties(t *testing.T) {
	props, err := parseProperties("[init.svc.zygote]: [running]\n[ro.x]: [two\nlines]\n[sys.boot_completed]: [1]\n[sys.powerctl]: []\n[sys.shutdown.requested]: [0userrequested]\n")
	if err != nil || props["init.svc.zygote"] != "running" || props["sys.boot_completed"] != "1" || props["sys.powerctl"] != "" ||
		props["sys.shutdown.requested"] != "0userrequested" {
		t.Errorf("%q %v", props, err)
	}
	for _, out := range []string{"", "getprop: not found\n"} {
		if props, err := parseProperties(out); err == nil {
			t.Errorf("%q: %q", out, props)
		}
	}
}
