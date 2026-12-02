//go:build windows

package emu

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/adb"
)

func TestSystemNotificationsQuieted(t *testing.T) {
	for out, want := range map[string]bool{
		"cc: a=-2\ncc wait: rounds=2 seconds=1\npolicy: no data warning or limit\nsafety_center: notifications off\nresult: ok\n": true,
		"result: ok\r\n": true,
		"cc failed: a=-1 (want -2)\nresult: failed\n": false,
		"result: ok\nsomething\n":                     false,
		"":                                            false,
	} {
		if got := systemNotificationsQuieted(out); got != want {
			t.Errorf("systemNotificationsQuieted(%q) = %v, want %v", out, got, want)
		}
	}
}

func TestParseQuietWait(t *testing.T) {
	for out, want := range map[string]quietWait{
		"cc: a=-2\ncc wait: rounds=3 seconds=2\npolicy: no data warning or limit\nresult: ok\n": {3, 2},
		"cc wait: rounds=1 seconds=0\r\nresult: ok\r\n":                                         {1, 0},
		"cc: a=-2\nresult: ok\n":        {},
		"cc wait: rounds=x seconds=1\n": {},
		"":                              {},
	} {
		if got := parseQuietWait(out); got != want {
			t.Errorf("parseQuietWait(%q) = %+v, want %+v", out, got, want)
		}
	}
}

// fakeQuietGuest answers the script with out / code and counts the runs.
type fakeQuietGuest struct {
	mu   sync.Mutex
	out  string
	code int
	runs int
}

func (f *fakeQuietGuest) run(context.Context) adb.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs++
	return adb.Result{Code: f.code, Out: f.out}
}

func (f *fakeQuietGuest) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs
}

func (m *Manager) quietNotificationsDone(i int) bool {
	return jsonTruthy(m.Root.InstanceMeta(i).Get(systemNotificationsQuietKey))
}

// Done once per instance, from the first boot on (a new instance's first session may download past the warning):
// later boots neither push nor run the script, so what the user changes afterwards stays.
func TestQuietSystemNotificationsOnce(t *testing.T) {
	m, warnings := newSoundTestManager(t)
	setInitialized(t, m, 1, false)
	ctx := context.Background()
	guest := &fakeQuietGuest{out: "result: ok\n"}
	m.quietSystemNotifications(ctx, 1, func(ctx context.Context) adb.Result {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > quietNotificationsTimeout {
			t.Errorf("adb has no short deadline: %v", deadline)
		}
		return guest.run(ctx)
	})
	if guest.calls() != 1 || !m.quietNotificationsDone(1) {
		t.Fatalf("first boot: runs %d, marker %v", guest.calls(), m.quietNotificationsDone(1))
	}
	m.quietSystemNotifications(ctx, 1, guest.run)
	m.quietSystemNotifications(ctx, 1, guest.run)
	if guest.calls() != 1 {
		t.Fatalf("later boots ran the script again: %d runs", guest.calls())
	}
	if m.quietNotificationsDone(0) || m.notificationSoundDone(1) || len(*warnings) != 0 {
		t.Fatalf("other instance done %v, sound marker %v, warnings %q", m.quietNotificationsDone(0), m.notificationSoundDone(1), *warnings)
	}
}

// A failed run (a check that did not read back, a non-zero exit, a push that failed, a cancelled start) leaves no
// marker, so the next boot tries again.
func TestQuietSystemNotificationsRetries(t *testing.T) {
	for name, c := range map[string]struct {
		out    string
		code   int
		cancel bool
		warn   string
	}{
		"policy stuck": {out: "cc: x=-2\npolicy failed: warningBytes=2147483648 limitBytes=-1\nresult: failed\n", code: 1, warn: "policy failed"},
		"exit 0 no ok": {out: "cc: x=-2\n", warn: "cc: x=-2"},
		"push failed":  {out: "推送 modavd-quietnotifs.sh 失败", code: -1, warn: "modavd-quietnotifs.sh"},
		"no output":    {code: 255, warn: "退出码 255"},
		"canceled":     {out: "result: ok\n", cancel: true, warn: context.Canceled.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			m, warnings := newSoundTestManager(t)
			guest := &fakeQuietGuest{out: c.out, code: c.code}
			runCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if c.cancel {
				cancel()
			}
			m.quietSystemNotifications(runCtx, 1, guest.run)
			if m.quietNotificationsDone(1) {
				t.Fatal("marker set after a failure")
			}
			if len(*warnings) != 1 || !strings.Contains((*warnings)[0], c.warn) {
				t.Fatalf("warnings %q, want one with %q", *warnings, c.warn)
			}
			before := guest.calls()
			guest.out, guest.code = "result: ok\n", 0
			m.quietSystemNotifications(context.Background(), 1, guest.run)
			if !m.quietNotificationsDone(1) || guest.calls() != before+1 {
				t.Fatalf("the next boot did not do it: done %v, runs %d", m.quietNotificationsDone(1), guest.calls())
			}
		})
	}
}

func TestQuietSystemNotificationsDeadline(t *testing.T) {
	m, warnings := newSoundTestManager(t)
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.quietSystemNotifications(ctx, 1, func(context.Context) adb.Result {
			close(started)
			<-release // adb cleanup still waiting on its pipes when the deadline expires
			return adb.Result{Out: "result: ok"}
		})
	}()
	select {
	case <-started:
	case <-done:
		t.Fatal("returned before running the script")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("waited for adb past the deadline")
	}
	if m.quietNotificationsDone(1) || len(*warnings) != 1 || !strings.Contains((*warnings)[0], context.DeadlineExceeded.Error()) {
		t.Fatalf("after timeout: marker %v, warnings %q", m.quietNotificationsDone(1), *warnings)
	}
}
