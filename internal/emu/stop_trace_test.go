package emu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/logx"
)

func TestShutdownTimingPhasesAndPrivacy(t *testing.T) {
	trace := &shutdownTrace{started: time.Now(), origin: "create-final"}
	calls := 0
	ops := stopOps{
		trace:   trace,
		prepare: func() (string, string) { return "", "" },
		home:    func(time.Duration) (bool, string) { return false, "" },
		sync: func(time.Duration) (bool, string) {
			r := trace.runSync(func() adb.Result {
				calls++
				if calls == 1 {
					return adb.Result{Code: 17, Out: "private sync"}
				}
				return adb.Result{}
			})
			return r.Code == 0, r.Out
		},
		graceful: func(d time.Duration) string {
			return gracefulShutdown(logx.Nop(), 3, d, gracefulSteps{
				trace:    trace,
				shutdown: func(time.Duration) adb.Result { return adb.Result{Code: 255, Out: "private svc"} },
				probe: func(time.Duration) adb.Result {
					return adb.Result{Out: "req=\nctl=private property\n" + shutdownProbeEnd + "\n"}
				},
				alive:    func() bool { return true },
				waitExit: func(time.Duration) {},
			})
		},
		consoleKill: func(time.Duration) error { trace.observeExit(); return nil },
		alive:       func() bool { return false },
	}
	method, ok, err := runStop(t.Context(), logx.Nop(), 3, false, trace.started, ops)
	if err != nil || !ok || method != "sync_kill" || calls != 2 {
		t.Fatalf("unexpected stop %q %v %v %d", method, ok, err, calls)
	}
	trace.finish(method, err)
	dir := t.TempDir()
	trace.save(dir, 3)
	data, err := os.ReadFile(filepath.Join(dir, "mas_3-shutdown-timing.log"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, token := range []string{"phase=private-adb start", "phase=private-adb return state=ready", "phase=sync send attempt=1", "phase=sync return attempt=1 rc=17", "phase=svc send attempt=1", "phase=svc return attempt=1 rc=255", "phase=shutdown-property observed name=sys.powerctl", "phase=fallback start path=graceful-failed", "phase=sync send attempt=2", "phase=sync return attempt=2 rc=0", "phase=qemu-exit observed", "phase=stop return method=sync_kill ok=true"} {
		idx := strings.Index(s, token)
		if idx < 0 {
			t.Fatalf("missing or out of order %s", token)
		}
		s = s[idx+len(token):]
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		head := strings.Fields(line)
		if _, err := time.Parse(time.RFC3339Nano, head[0]); err != nil || !strings.Contains(line, "stop=create-final") {
			t.Fatalf("bad event %q", line)
		}
	}
	for _, secret := range []string{"private sync", "private svc", "private property"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("leaked %q", secret)
		}
	}
}

func TestShutdownTimingOriginsAndUnknown(t *testing.T) {
	cases := []struct {
		opt         StopOptions
		interrupted bool
		want        string
	}{
		{StopOptions{}, false, "ordinary"},
		{StopOptions{}, true, "cancel-create"},
		{StopOptions{creating: true}, false, "create-other"},
		{StopOptions{creating: true, traceOrigin: "create-kernelsu-restart"}, false, "create-kernelsu-restart"},
		{StopOptions{creating: true, traceOrigin: "create-final"}, false, "create-final"},
	}
	for _, c := range cases {
		if got := shutdownOrigin(c.opt, c.interrupted); got != c.want {
			t.Fatalf("got %q want %q", got, c.want)
		}
	}
	trace := &shutdownTrace{started: time.Now(), origin: "ordinary"}
	trace.probe("private diagnostic", 255)
	trace.finish("force", nil)
	s := trace.lines.String()
	for _, want := range []string{"probe-inconclusive rc=255", "phase=shutdown-property not-observed", "phase=qemu-exit not-observed"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %s in %s", want, s)
		}
	}
	if strings.Contains(s, "private diagnostic") {
		t.Fatal("probe output was recorded")
	}
}
