package guestctl

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestWorkArg(t *testing.T) {
	id := ToolID([]byte("tool"))
	for _, p := range []WorkPlan{
		{DownloadDisk: "on", ResourceWatch: "on", Prefetch: id, NetProbe: "on", App: "com.example.game_1"},
		{DownloadDisk: "off", ResourceWatch: "off", Prefetch: "off"},
		{NetProbe: "on"},
	} {
		arg := p.Arg()
		if strings.ContainsAny(arg, " \"") {
			t.Errorf("%q is more than one argument", arg)
		}
		if got := parseWork("quiet " + arg + " modavd.minitouch=1\n"); got != p {
			t.Errorf("%q gave %+v, want %+v", arg, got, p)
		}
	}
	if arg := (WorkPlan{App: "com.example.game"}).Arg(); arg != "" {
		t.Errorf("nothing to do gave %q", arg)
	}
	// The prefetch needs its app; it goes to the host with a name that does not fit.
	for _, app := range []string{"com." + strings.Repeat("x", maxApp), "com.a b", "com.a,netprobe:on", "game"} {
		if got := parseWork((WorkPlan{DownloadDisk: "on", Prefetch: id, App: app}).Arg()); got != (WorkPlan{DownloadDisk: "on"}) {
			t.Errorf("%.20q: %+v", app, got)
		}
	}
	for _, line := range []string{"", "modavd.work=", "xmodavd.work=dldisk:on", "modavd.work=dldisk:maybe,reswatch,prefetch:x,app:;reboot,new:on"} {
		if got := parseWork(line); got != (WorkPlan{}) {
			t.Errorf("%q: %+v", line, got)
		}
	}
}

func TestHasWiFi(t *testing.T) {
	const cell = "  NetworkAgentInfo{network{100}  lp{...}  nc{[ Transports: CELLULAR Capabilities: MMS&INTERNET&NOT_METERED ]}}\n"
	const wifi = "  NetworkAgentInfo{network{101}  lp{...}  nc{[ Transports: WIFI Capabilities: NOT_METERED&INTERNET ]}}\n"
	for text, want := range map[string]bool{"": false, cell: false, cell + wifi: true, wifi: true,
		cell + "NetworkRequest [ REQUEST id=3, [ Transports: WIFI Capabilities: INTERNET ] ]\n": false} {
		if got := hasWiFi(text); got != want {
			t.Errorf("%v for %q", got, text)
		}
	}
}

func TestWorkPartText(t *testing.T) {
	for _, p := range []WorkPart{{}, {Pending: true}, {Code: 1, Out: "a b=c\n下载盘", Status: "watchers: 12\nboot: none\n"}} {
		text := p.String()
		if strings.ContainsAny(text, " \n") {
			t.Errorf("%q does not fit into the answer", text)
		}
		if got, ok := parsePart(text); !ok || got != p {
			t.Errorf("%q gave %+v, want %+v", text, got, p)
		}
	}
	if got := (WorkPart{Out: strings.Repeat("x", 9000), Status: strings.Repeat("y", 9000)}).String(); 4*len(got) > 32<<10 {
		t.Errorf("four parts of %d bytes do not fit into one write", len(got))
	}
	for _, text := range []string{"", "0", "0.a", "x..", "0.!.", "0.YQ==."} {
		if _, ok := parsePart(text); ok {
			t.Errorf("%q was accepted", text)
		}
	}
}

// workGuest answers like QEMU, one connection after the other; answer says what the n-th question gets.
func workGuest(t *testing.T, answer func(n int, id string) string) (path string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ctl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path = filepath.Join(dir, "s")
	if err := try(path); err != nil {
		t.Skipf("no Unix sockets here: %v", err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for n := 0; ; {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			for in := bufio.NewScanner(conn); in.Scan(); {
				if verb, id, err := parseRequest(in.Text()); err == nil && verb == AfterBoot {
					conn.Write([]byte(answer(n, id)))
					n++
				}
			}
			conn.Close()
		}
	}()
	return path
}

func TestReadWork(t *testing.T) {
	done := WorkPart{Out: "started", Status: "watchers: 7"}
	path := workGuest(t, func(n int, id string) string {
		if n < 2 {
			return "OK " + id + " boot=a dldisk=pending netprobe=0..\n"
		}
		return "OK " + id + " boot=a new=1 dldisk=" + done.String() + " netprobe=0..\n"
	})
	got, err := ReadWork(t.Context(), path, time.Second, time.Minute)
	if want := (WorkResult{DownloadDisk: done, NetProbe: {}}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v, want %+v", got, err, want)
	}

	path = workGuest(t, func(_ int, id string) string { return "OK " + id + " boot=a dldisk=pending\n" })
	if got, err := ReadWork(t.Context(), path, time.Second, 300*time.Millisecond); err != nil || got.PendingNames() != DownloadDisk {
		t.Errorf("a part that does not end: %+v %v", got, err)
	}

	path = workGuest(t, func(n int, id string) string {
		return "OK " + id + " boot=" + []string{"a", "b"}[min(n, 1)] + " dldisk=pending\n"
	})
	if _, err := ReadWork(t.Context(), path, time.Second, time.Minute); err != errRebooted {
		t.Errorf("another boot: %v", err)
	}

	path = workGuest(t, func(_ int, id string) string { return "ERR " + id + " unknown request\n" })
	started := time.Now()
	if _, err := ReadWork(t.Context(), path, time.Minute, time.Minute); !errors.Is(err, ErrUnknown) || time.Since(started) > 10*time.Second {
		t.Errorf("an old guest program: %v after %v", err, time.Since(started))
	}

	if _, err := ReadWork(t.Context(), filepath.Join(t.TempDir(), "none"), 0, time.Minute); err != ErrNoAnswer {
		t.Errorf("nobody there: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ReadWork(ctx, "", time.Minute, time.Minute); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}
