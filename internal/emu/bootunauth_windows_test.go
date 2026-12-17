package emu

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/win"
)

// unauthFakes makes q the qemu of every boot wait, adb never answers the boot probe until authorized is set, and
// counts the unauthorized asks, the private server restarts and the RegisterBooted tries (registered says what the
// latter returns, and may authorize). The timings are short.
type unauthFakes struct {
	authorized atomic.Bool
	asks       atomic.Int32
	restarts   atomic.Int32
	registers  atomic.Int32
	onRegister func() bool
}

func newUnauthFakes(t *testing.T, q win.Process) *unauthFakes {
	t.Helper()
	f := &unauthFakes{}
	withVar(t, &bootPollInterval, 50*time.Millisecond)
	withVar(t, &adbUnauthorizedEvery, 50*time.Millisecond)
	withVar(t, &adbUnauthorizedFor, 300*time.Millisecond)
	withVar(t, &adbUnauthorizedAfterRestart, 800*time.Millisecond)
	withVar(t, &bootRegisterEvery, 100*time.Millisecond)
	withVar(t, &waitBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
		ok := f.authorized.Load()
		return ok, ok
	})
	withVar(t, &waitBootUnauthorized, func(context.Context, *Manager, int) bool {
		f.asks.Add(1)
		return !f.authorized.Load()
	})
	withVar(t, &restartPrivateAdb, func(context.Context, *Manager) (bool, error) {
		f.restarts.Add(1)
		return true, nil
	})
	withVar(t, &registerBooted, func(context.Context, *Manager, int) bool {
		f.registers.Add(1)
		if f.onRegister != nil {
			return f.onRegister()
		}
		return false
	})
	return f
}

// A new-engine instance whose adb answers "unauthorized" (a private server started by another program with another
// key): after adbUnauthorizedFor the server is restarted once, the instance is registered with the new one, and the
// boot wait goes on and succeeds (ModAVD/ModAVD#662).
func TestWaitBootNextRestartsAdbOnUnauthorized(t *testing.T) {
	m, logs := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	f.onRegister = func() bool { f.authorized.Store(true); return true }
	t0 := time.Now()
	p, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil)
	if err != nil || p.PID != q.PID {
		t.Fatalf("waitBoot = %+v, %v", p, err)
	}
	if time.Since(t0) < 250*time.Millisecond {
		t.Errorf("restarted after %v, before adbUnauthorizedFor", time.Since(t0))
	}
	if f.restarts.Load() != 1 || f.registers.Load() != 1 {
		t.Errorf("%d restarts, %d registrations, want one each", f.restarts.Load(), f.registers.Load())
	}
	if !strings.Contains(strings.Join(logs.Messages(), "\n"), "拒绝了私有 adb server（unauthorized）") {
		t.Errorf("no warning in the log: %s", strings.Join(logs.Messages(), "\n"))
	}
}

// Still unauthorized after the one restart: the wait ends with the explanation, long before the boot timeout, and the
// server was restarted once only. The environment variables that move the emulator's adbkey are named.
func TestWaitBootNextUnauthorizedAfterRestart(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	t.Setenv("ANDROID_EMULATOR_HOME", `Z:\elsewhere\emu`)
	t.Setenv("ANDROID_PREFS_ROOT", "")
	t0 := time.Now()
	_, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil)
	if errs.CodeOf(err) != errs.Timeout {
		t.Fatalf("err %v", err)
	}
	for _, want := range []string{"安卓已经开好了", "（unauthorized）", "ANDROID_EMULATOR_HOME=Z:\\elsewhere\\emu", "日志见 "} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "ANDROID_PREFS_ROOT=") {
		t.Errorf("names a variable that is not set: %v", err)
	}
	if d := time.Since(t0); d > time.Minute {
		t.Errorf("waited %v", d)
	}
	if f.restarts.Load() != 1 {
		t.Errorf("%d restarts, want exactly one", f.restarts.Load())
	}
	if f.registers.Load() < 1 {
		t.Error("the instance was never registered with the restarted server")
	}
}

// The classic engine's images never ask for a key: its boot wait does not ask about "unauthorized" and never restarts
// the private server, whatever the probe sees.
func TestWaitBootClassicNeverRestartsAdb(t *testing.T) {
	m, _ := opsTestManager(t)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	_, err := m.waitBoot(context.Background(), 3, 1500*time.Millisecond, &q, nil, "", &progressor{}, nil, nil, nil)
	if errs.CodeOf(err) != errs.Timeout || !strings.Contains(err.Error(), "启动超时") {
		t.Fatalf("err %v", err)
	}
	if f.asks.Load() != 0 || f.restarts.Load() != 0 || f.registers.Load() != 0 {
		t.Errorf("classic: %d asks, %d restarts, %d registrations", f.asks.Load(), f.restarts.Load(), f.registers.Load())
	}
}

// An unauthorized that goes away by itself (adbd settling) is no reason to restart anything.
func TestWaitBootNextShortUnauthorizedIsLeftAlone(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	go func() { time.Sleep(150 * time.Millisecond); f.authorized.Store(true) }()
	if _, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil); err != nil {
		t.Fatalf("waitBoot: %v", err)
	}
	if f.restarts.Load() != 0 {
		t.Errorf("restarted %d times for a short unauthorized", f.restarts.Load())
	}
}

// An "unauthorized" that adb answered in between is not one continuous streak: an answer starts the count again, so
// a later short one does not add up to adbUnauthorizedFor and the shared server is not restarted.
func TestWaitBootNextAnsweredResetsUnauthorizedTimer(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	// the boot probe answers while the boot is not complete yet (Android still starting): adb is reachable
	var booted atomic.Bool
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
		if f.authorized.Load() {
			return booted.Load(), true
		}
		return false, false
	})
	go func() {
		// unauthorized 200 ms, answered 150 ms, unauthorized 150 ms: 350 ms in all, no 300 ms in a row
		time.Sleep(200 * time.Millisecond)
		f.authorized.Store(true)
		time.Sleep(150 * time.Millisecond)
		f.authorized.Store(false)
		time.Sleep(150 * time.Millisecond)
		booted.Store(true)
		f.authorized.Store(true)
	}()
	if _, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil); err != nil {
		t.Fatalf("waitBoot: %v", err)
	}
	if f.restarts.Load() != 0 {
		t.Errorf("restarted %d times: the unauthorized was not continuous", f.restarts.Load())
	}
}

// A restart that fails ends the wait with a restart error: the keys are not blamed ("still unauthorized") for a
// restart that never happened.
func TestWaitBootNextRestartFailed(t *testing.T) {
	for _, c := range []struct {
		name string
		up   bool
		err  error
		want string
	}{
		{"the old server stays", false, errs.New(errs.Internal, "端口 20391 上的 adb server 在 kill-server 之后仍在监听，没有重启"), "kill-server"},
		{"the new server does not listen", false, nil, "没有监听上"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := nextInstance(t, m)
			q, _ := startSleeper(t)
			f := newUnauthFakes(t, q)
			withVar(t, &restartPrivateAdb, func(context.Context, *Manager) (bool, error) {
				f.restarts.Add(1)
				return c.up, c.err
			})
			_, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil)
			if err == nil {
				t.Fatal("waitBoot went on after a failed restart")
			}
			if !strings.Contains(err.Error(), "重启失败") || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error does not report the restart failure: %v", err)
			}
			for _, avoid := range []string{"安卓已经开好了", "仍然连续"} {
				if strings.Contains(err.Error(), avoid) {
					t.Errorf("error blames the keys (%q): %v", avoid, err)
				}
			}
			if f.restarts.Load() != 1 {
				t.Errorf("%d restarts, want one", f.restarts.Load())
			}
		})
	}
}

// Another instance on the same private server is online: restarting the server would interrupt it, so the wait does
// not restart it and says so. It does not claim that the key is fine or that a restart cannot help.
func TestWaitBootNextUnauthorizedOtherInstanceOnline(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	q, _ := startSleeper(t)
	f := newUnauthFakes(t, q)
	withVar(t, &otherInstanceOnline, func(context.Context, *Manager, int) bool { return true })
	_, err := m.waitBoot(context.Background(), i, time.Hour, &q, nil, "", &progressor{}, nil, nil, nil)
	if errs.CodeOf(err) != errs.Timeout {
		t.Fatalf("err %v", err)
	}
	for _, want := range []string{"别的实例在线", "没有尝试重启"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	for _, avoid := range []string{"密钥没问题", "换不到"} {
		if strings.Contains(err.Error(), avoid) {
			t.Errorf("error claims %q: %v", avoid, err)
		}
	}
	if f.restarts.Load() != 0 {
		t.Errorf("%d restarts with another instance online", f.restarts.Load())
	}
}
