package shutdown

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/emu/contract"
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

// A guest that refuses adb and lets every direct request run into its time limit was neither saved nor shut down, so it
// stays on (ModAVD/ModAVD#990). One that took the shutdown is ended like any other that does not get done with it.
func TestDirectSilentAndADBRefused(t *testing.T) {
	const refused = "adb.exe: device unauthorized.\nThis adb server's $ADB_VENDOR_KEYS is not set"
	for _, tc := range []struct {
		name                          string
		accepts, lastSync, endRefused bool
		method                        string
		killed                        bool
	}{
		{name: "nothing answers", method: "graceful"},
		{name: "nothing answers while creating", endRefused: true, method: "sync_kill", killed: true},
		{name: "the shutdown was taken but does not end", accepts: true, method: "sync_kill", killed: true},
		{name: "saved at last", lastSync: true, method: "sync_kill", killed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				killed, syncs := false, 0
				silent := func(d time.Duration) (bool, string) { time.Sleep(d); return false, "i/o timeout" }
				ops := Ops{
					Prepare:  func() (string, string) { return "", "" },
					Home:     func(time.Duration) (bool, string) { return false, refused },
					Sync:     func(time.Duration) (bool, string) { return false, refused },
					Graceful: func(d time.Duration) string { time.Sleep(d); return "关机命令返回码 1: " + refused },
					Alive:    func() bool { return !killed },
					Direct: func() *Direct {
						return &Direct{Home: silent, Crashed: func() bool { return false }, Close: func() {}, WaitExit: func(d time.Duration) { time.Sleep(d) },
							Sync: func(d time.Duration) (bool, string) {
								if syncs++; syncs == 2 && tc.lastSync {
									return true, ""
								}
								return silent(d)
							},
							Shutdown: func(d time.Duration) string {
								if tc.accepts {
									return ""
								}
								time.Sleep(d)
								return "i/o timeout"
							}}
					},
					ConsoleKill: func(time.Duration) error { killed = true; return nil },
					ForceKill:   func(time.Duration) error { killed = true; return nil },
				}
				p := DefaultPolicy()
				p.EndRefused = tc.endRefused
				started := time.Now()
				method, _, err := p.Run(t.Context(), logx.Nop(), 3, false, started, ops)
				if method != tc.method || killed != tc.killed || errors.Is(err, contract.ErrADBRefused) == tc.killed || tc.killed && err != nil {
					t.Errorf("method %q killed %v err %v", method, killed, err)
				}
				if d := time.Since(started); d > Budget {
					t.Errorf("took %v", d)
				}
			})
		})
	}
}
