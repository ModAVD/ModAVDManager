//go:build linux

package guestctl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestServerRejectsEverythingElse(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[0])
	go (&server{port: fds[1]}).run()
	const id = "0123456789abcdef"
	in := strings.Repeat("x", 3*maxLine) + "\n\nRUN " + id + "\nSYNC " + id + " x\nSYN"
	unix.Write(fds[0], []byte(in))
	time.Sleep(50 * time.Millisecond)
	unix.Write(fds[0], []byte("C "+id+"\n"))
	var out string
	buf := make([]byte, 1024)
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && !strings.Contains(out, "OK "); {
		if n, _ := unix.Read(fds[0], buf); n > 0 {
			out += string(buf[:n])
			continue
		}
		time.Sleep(10 * time.Millisecond)
	}
	if want := "ERR " + id + " unknown request\nOK " + id + "\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestOpenPortByName(t *testing.T) {
	class, dev := t.TempDir(), t.TempDir()
	for port, name := range map[string]string{"vport0p1": "modem\n", "vport0p2": PortName + "\n"} {
		if err := os.Mkdir(filepath.Join(class, port), 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(class, port, "name"), []byte(name), 0o644)
		os.WriteFile(filepath.Join(dev, port), nil, 0o666)
	}
	fd, err := openPort(class, dev)
	if os.Getuid() != 0 {
		if err == nil {
			t.Error("a port that is not ours was opened")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	unix.Close(fd)
	if fi, _ := os.Stat(filepath.Join(dev, "vport0p2")); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
}

func TestBeginsAfterTheCommandReturned(t *testing.T) {
	ended := make(chan struct{})
	close(ended)
	started := time.Now()
	shown := func() bool { return time.Since(started) > 150*time.Millisecond }
	if !begins(ended, shown, 10*time.Second, 5*time.Second) {
		t.Error("a shutdown that showed after svc had returned was missed")
	}
	never := func() bool { return false }
	started = time.Now()
	if begins(ended, never, 10*time.Second, 100*time.Millisecond) || time.Since(started) > 5*time.Second {
		t.Errorf("no shutdown: gave up after %v", time.Since(started))
	}
	started = time.Now()
	if begins(make(chan struct{}), never, 100*time.Millisecond, 10*time.Second) || time.Since(started) > 5*time.Second {
		t.Errorf("svc hangs: gave up after %v", time.Since(started))
	}
}

func TestShutBy(t *testing.T) {
	for _, c := range []struct {
		powerctl, zygote string
		want             bool
	}{
		{"shutdown,userrequested", "running", true},
		{"", "stopped", true}, // Android 17 empties sys.powerctl while it stops its services
		{"", "stopping", true},
		{"", "restarting", false},
		{"", "running", false},
	} {
		if got := shutBy(c.powerctl, c.zygote); got != c.want {
			t.Errorf("%q %q: %v", c.powerctl, c.zygote, got)
		}
	}
}

func TestGoingDown(t *testing.T) {
	for _, c := range []struct {
		name  string
		props map[string]string
		fails string
		want  string
		ok    bool
	}{
		{"runs", map[string]string{"init.svc.zygote": "running"}, "", "0", true},
		{"not started yet", nil, "", "0", true},
		{"the framework shuts down", map[string]string{"sys.shutdown.requested": "0userrequested", "init.svc.zygote": "running"}, "", "1", true},
		{"init shuts down", map[string]string{"sys.powerctl": "shutdown,userrequested", "init.svc.zygote": "running"}, "", "1", true},
		{"init stops the services", map[string]string{"init.svc.zygote": "stopped"}, "", "1", true},
		{"the framework crashed", map[string]string{"init.svc.zygote": "restarting"}, "", "0", true},
		{"nothing can be read", nil, "sys.shutdown.requested", "", false},
		{"not all can be read", map[string]string{"init.svc.zygote": "running"}, "init.svc.zygote", "", false},
	} {
		down, ok := (&server{}).goingDown(func(name string) (string, error) {
			if name == c.fails {
				return "", os.ErrDeadlineExceeded
			}
			return c.props[name], nil
		})
		if down != c.want || ok != c.ok {
			t.Errorf("%s: %q %v", c.name, down, ok)
		}
	}
	s := &server{}
	s.shuttingDown.Store(true)
	if down, ok := s.goingDown(nil); down != "1" || !ok {
		t.Errorf("our own shutdown: %q %v", down, ok)
	}
}
