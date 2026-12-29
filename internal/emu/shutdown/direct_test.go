package shutdown

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/logx"
)

// directFixture is a guest whose adb and direct way work or not; calls lists what was asked.
type directFixture struct {
	calls                           []string
	adbProblem                      string
	adbOK, syncOK, shutdownOK, dies bool
	crash                           bool
}

func (f *directFixture) run(t *testing.T, force bool) (method string, synced, crashed bool, err error) {
	t.Helper()
	alive, closed := true, false
	note := func(s string) { f.calls = append(f.calls, s) }
	adb := func(name string) (bool, string) {
		note("adb-" + name)
		if f.adbOK {
			return true, ""
		}
		return false, "error: device unauthorized."
	}
	ops := Ops{
		Prepare: func() (string, string) { return "", f.adbProblem },
		Home: func(time.Duration) (bool, string) {
			_, failure := adb("home")
			return false, failure
		},
		Sync: func(time.Duration) (bool, string) { return adb("sync") },
		Graceful: func(time.Duration) string {
			ok, failure := adb("shutdown")
			if ok {
				alive = false
			}
			return failure
		},
		Alive:       func() bool { return alive },
		ConsoleKill: func(time.Duration) error { note("kill"); alive = false; return nil },
		ForceKill:   func(time.Duration) error { note("terminate"); alive = false; return nil },
		OnCrash:     func() { crashed = true },
		Direct: func() *Direct {
			return &Direct{
				Home: func(time.Duration) (bool, string) { note("home"); return false, "" },
				Sync: func(time.Duration) (bool, string) { note("sync"); return f.syncOK, "no answer" },
				Shutdown: func(d time.Duration) string {
					note("shutdown")
					if d <= 0 || d > DirectShutdownTimeout {
						t.Errorf("shutdown got %v", d)
					}
					if !f.shutdownOK {
						return "no answer"
					}
					alive = !f.dies
					return ""
				},
				WaitExit: func(time.Duration) {},
				Crashed:  func() bool { return f.crash },
				Close:    func() { closed = true },
			}
		},
	}
	method, synced, err = DefaultPolicy().Run(context.Background(), logx.New(func(logx.Level, string) {}), 0, force, time.Now(), ops)
	if !closed {
		t.Error("the connection was left open")
	}
	return
}

func TestDirectShutdown(t *testing.T) {
	for _, c := range []struct {
		name    string
		f       directFixture
		force   bool
		method  string
		synced  bool
		crashed bool
		refused bool
		calls   string
	}{
		{name: "adb works", f: directFixture{adbOK: true, syncOK: true, shutdownOK: true, dies: true},
			method: "graceful", synced: true, calls: "adb-home sync shutdown"},
		{name: "adb refused", f: directFixture{syncOK: true, shutdownOK: true, dies: true},
			method: "graceful", synced: true, calls: "adb-home home sync shutdown"},
		{name: "no adb server", f: directFixture{adbProblem: "server down", syncOK: true, shutdownOK: true, dies: true},
			method: "graceful", synced: true, calls: "home sync shutdown"},
		{name: "system_server crashed", f: directFixture{adbOK: true, syncOK: true, shutdownOK: true, dies: true, crash: true},
			method: "graceful", synced: true, crashed: true, calls: "adb-home sync shutdown"},
		{name: "guest stops answering, adb takes over", f: directFixture{adbOK: true},
			method: "graceful", synced: true, calls: "adb-home sync adb-sync shutdown adb-shutdown"},
		{name: "nothing answers and adb is refused", f: directFixture{},
			method: "graceful", refused: true, calls: "adb-home home sync adb-sync shutdown adb-shutdown sync adb-sync"},
		{name: "Android never ends", f: directFixture{syncOK: true, shutdownOK: true},
			method: "sync_kill", synced: true, calls: "adb-home home sync shutdown sync kill"},
		{name: "force", f: directFixture{adbProblem: "server down", syncOK: true}, force: true,
			method: "force", synced: true, calls: "sync terminate"},
	} {
		t.Run(c.name, func(t *testing.T) {
			method, synced, crashed, err := c.f.run(t, c.force)
			if got := strings.Join(c.f.calls, " "); method != c.method || synced != c.synced || crashed != c.crashed ||
				(err != nil) != c.refused || got != c.calls {
				t.Errorf("%s synced=%v crashed=%v err=%v\n got %s\nwant %s", method, synced, crashed, err, got, c.calls)
			}
		})
	}
}

// However slow both ways are, the steps before the shutdown take no more than they did with adb alone: Android keeps the
// 14 s that Budget counts on.
func TestDirectKeepsAndroidsTime(t *testing.T) {
	for _, problem := range []string{"", "server down"} {
		for _, adbShare := range []time.Duration{0, time.Second, 1900 * time.Millisecond, time.Hour} {
			synctest.Test(t, func(t *testing.T) {
				alive := true
				slow := func(share time.Duration) func(time.Duration) (bool, string) {
					return func(d time.Duration) (bool, string) { time.Sleep(min(share, d)); return false, "slow" }
				}
				home := func(d time.Duration) (bool, string) { time.Sleep(d); return true, "" }
				var window time.Duration
				ops := Ops{
					Prepare:  func() (string, string) { time.Sleep(AdbServerStartOnClose); return "", problem },
					Home:     slow(adbShare),
					Sync:     slow(time.Hour),
					Graceful: func(time.Duration) string { t.Error("adb was asked"); return "" },
					Alive:    func() bool { return alive },
					Direct: func() *Direct {
						time.Sleep(2500 * time.Millisecond) // the longest that emu's directStop takes
						return &Direct{Home: home, Sync: slow(time.Second), Crashed: func() bool { return false }, Close: func() {},
							Shutdown: func(time.Duration) string { return "" },
							WaitExit: func(d time.Duration) { window, alive = d, false }}
					},
				}
				method, _, err := DefaultPolicy().Run(t.Context(), logx.New(func(logx.Level, string) {}), 0, false, time.Now(), ops)
				if method != "graceful" || err != nil || window < 14*time.Second {
					t.Errorf("problem %q, adb takes %v: %s %v, %v left for Android", problem, adbShare, method, err, window)
				}
			})
		}
	}
}
