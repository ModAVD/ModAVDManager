//go:build windows

package emu

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/logx"
)

func TestSystemNotificationsQuieted(t *testing.T) {
	for out, want := range map[string]bool{
		"cc: a=-2\ncc wait: rounds=2 seconds=1\npolicy: no data warning or limit\npart data: ok\nresult: ok\n": true,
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

func TestQuietPartDone(t *testing.T) {
	out := "cc: a=-2\npart data: ok\r\nsafety_center failed: x\npart safety: failed\nresult: failed\n"
	for part, want := range map[string]bool{"data": true, "safety": false, "other": false} {
		if got := quietPartDone(out, part); got != want {
			t.Errorf("quietPartDone(%q) = %v, want %v", part, got, want)
		}
	}
	if quietPartDone("xpart data: ok\npart data: okay\n", "data") {
		t.Error("a line that only contains the words counts")
	}
}

func TestParseQuietWait(t *testing.T) {
	for out, want := range map[string]quietWait{
		"cc: a=-2\ncc wait: rounds=3 seconds=2\npolicy: no data warning or limit\nresult: ok\n": {3, 2, ""},
		"cc wait: rounds=1 seconds=0\r\nresult: ok\r\n":                                         {1, 0, ""},
		"cc wait: rounds=13 seconds=12 sim=ABSENT\ncc: sim=ABSENT (not LOADED within 12 s)\n":   {13, 12, "ABSENT"},
		"cc: a=-2\nresult: ok\n":        {},
		"cc wait: rounds=x seconds=1\n": {},
		"":                              {},
	} {
		if got := parseQuietWait(out); got != want {
			t.Errorf("parseQuietWait(%q) = %+v, want %+v", out, got, want)
		}
	}
}

// fakeQuietGuest answers the script with out / code and records the parts it was asked to do. A part that is in out
// as "part <name>: ok" is one it did.
type fakeQuietGuest struct {
	mu   sync.Mutex
	out  string
	code int
	runs [][]string
}

func okOut(parts ...string) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString("part " + p + ": ok\n")
	}
	return b.String() + "result: ok\n"
}

func (f *fakeQuietGuest) run(_ context.Context, parts []string) adb.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, slices.Clone(parts))
	return adb.Result{Code: f.code, Out: f.out}
}

func (f *fakeQuietGuest) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

func (f *fakeQuietGuest) lastParts() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.runs) == 0 {
		return ""
	}
	return strings.Join(f.runs[len(f.runs)-1], " ")
}

// newQuietTestManager is newSoundTestManager that also keeps the other log lines.
func newQuietTestManager(t *testing.T) (m *Manager, warnings, infos *[]string) {
	t.Helper()
	var mu sync.Mutex
	w, in := []string{}, []string{}
	m = New(managerTestRoot(t, 1), logx.New(func(level logx.Level, message string) {
		mu.Lock()
		defer mu.Unlock()
		if level == logx.Warn {
			w = append(w, message)
		} else {
			in = append(in, message)
		}
	}))
	setInitialized(t, m, 1, true)
	return m, &w, &in
}

func (m *Manager) dataAlertsDone(i int) bool {
	return jsonTruthy(m.Root.InstanceMeta(i).Get(dataAlertsQuietKey))
}

func (m *Manager) safetyCenterDone(i int) bool {
	return jsonTruthy(m.Root.InstanceMeta(i).Get(safetyCenterQuietKey))
}

func (m *Manager) quietNotificationsDone(i int) bool {
	return m.dataAlertsDone(i) && m.safetyCenterDone(i)
}

// Each part once per instance: an instance that has been through its first boot gets both at its next boot, and later
// boots neither push nor run the script, so what the user changes afterwards stays.
func TestQuietSystemNotificationsOnce(t *testing.T) {
	m, warnings := newSoundTestManager(t)
	ctx := context.Background()
	guest := &fakeQuietGuest{out: okOut("data", "safety")}
	m.quietSystemNotifications(ctx, 1, func(ctx context.Context, parts []string) adb.Result {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > quietNotificationsTimeout {
			t.Errorf("adb has no short deadline: %v", deadline)
		}
		return guest.run(ctx, parts)
	})
	if guest.calls() != 1 || guest.lastParts() != "data safety" || !m.quietNotificationsDone(1) {
		t.Fatalf("first run: runs %d (%q), markers %v %v", guest.calls(), guest.lastParts(), m.dataAlertsDone(1), m.safetyCenterDone(1))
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

// The first boot of a new instance (not initialized yet) only does the data part: Google Play services writes the
// Safety Center flag back some seconds after it was set. The next boot does the other part, and only that one.
func TestQuietSystemNotificationsSafetyWaitsForFirstBoot(t *testing.T) {
	m, warnings, infos := newQuietTestManager(t)
	setInitialized(t, m, 1, false)
	ctx := context.Background()
	guest := &fakeQuietGuest{out: okOut("data")}
	m.quietSystemNotifications(ctx, 1, guest.run)
	if guest.calls() != 1 || guest.lastParts() != "data" || !m.dataAlertsDone(1) || m.safetyCenterDone(1) {
		t.Fatalf("first boot: runs %d (%q), markers %v %v", guest.calls(), guest.lastParts(), m.dataAlertsDone(1), m.safetyCenterDone(1))
	}
	if !slices.ContainsFunc(*infos, func(s string) bool { return strings.Contains(s, "留到下次开机") }) {
		t.Errorf("first boot did not say the Safety Center part is left for the next boot: %q", *infos)
	}
	m.quietSystemNotifications(ctx, 1, guest.run) // still the first boot (e.g. a resumed create): nothing new to do
	if guest.calls() != 1 {
		t.Fatalf("a second run before the instance is initialized did something: %d runs", guest.calls())
	}
	setInitialized(t, m, 1, true)
	guest.out = okOut("safety")
	m.quietSystemNotifications(ctx, 1, guest.run)
	if guest.calls() != 2 || guest.lastParts() != "safety" || !m.quietNotificationsDone(1) {
		t.Fatalf("next boot: runs %d (%q), markers %v %v", guest.calls(), guest.lastParts(), m.dataAlertsDone(1), m.safetyCenterDone(1))
	}
	m.quietSystemNotifications(ctx, 1, guest.run)
	if guest.calls() != 2 || len(*warnings) != 0 {
		t.Fatalf("after both: runs %d, warnings %q", guest.calls(), *warnings)
	}
}

// A part that did not get done leaves its own marker unset and the next boot does just that part; the part that did
// get done is recorded even though the script failed as a whole.
func TestQuietSystemNotificationsPartial(t *testing.T) {
	m, warnings := newSoundTestManager(t)
	ctx := context.Background()
	guest := &fakeQuietGuest{out: "cc: x=-2\npart data: ok\nsafety_center failed: notifications_enabled=true\npart safety: failed\nresult: failed\n", code: 1}
	m.quietSystemNotifications(ctx, 1, guest.run)
	if !m.dataAlertsDone(1) || m.safetyCenterDone(1) || len(*warnings) != 1 || !strings.Contains((*warnings)[0], "safety_center failed") {
		t.Fatalf("markers %v %v, warnings %q", m.dataAlertsDone(1), m.safetyCenterDone(1), *warnings)
	}
	guest.out, guest.code = okOut("safety"), 0
	m.quietSystemNotifications(ctx, 1, guest.run)
	if guest.calls() != 2 || guest.lastParts() != "safety" || !m.quietNotificationsDone(1) {
		t.Fatalf("retry: runs %d (%q), markers %v %v", guest.calls(), guest.lastParts(), m.dataAlertsDone(1), m.safetyCenterDone(1))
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
		"policy stuck": {out: "cc: x=-2\npolicy failed: warningBytes=2147483648 limitBytes=-1\npart data: failed\npart safety: ok\nresult: failed\n", code: 1, warn: "policy failed"},
		"exit 0 no ok": {out: "cc: x=-2\n", warn: "cc: x=-2"},
		"push failed":  {out: "推送 modavd-quietnotifs.sh 失败", code: -1, warn: "modavd-quietnotifs.sh"},
		"no output":    {code: 255, warn: "退出码 255"},
		"canceled":     {out: okOut("data", "safety"), cancel: true, warn: context.Canceled.Error()},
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
			if m.dataAlertsDone(1) {
				t.Fatal("data marker set after a failure")
			}
			if len(*warnings) != 1 || !strings.Contains((*warnings)[0], c.warn) {
				t.Fatalf("warnings %q, want one with %q", *warnings, c.warn)
			}
			before := guest.calls()
			guest.out, guest.code = okOut("data", "safety"), 0
			m.quietSystemNotifications(context.Background(), 1, guest.run)
			if !m.quietNotificationsDone(1) || guest.calls() != before+1 {
				t.Fatalf("the next boot did not do it: done %v %v, runs %d", m.dataAlertsDone(1), m.safetyCenterDone(1), guest.calls())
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
		m.quietSystemNotifications(ctx, 1, func(context.Context, []string) adb.Result {
			close(started)
			<-release // adb cleanup still waiting on its pipes when the deadline expires
			return adb.Result{Out: okOut("data", "safety")}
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
	if m.dataAlertsDone(1) || m.safetyCenterDone(1) || len(*warnings) != 1 || !strings.Contains((*warnings)[0], context.DeadlineExceeded.Error()) {
		t.Fatalf("after timeout: markers %v %v, warnings %q", m.dataAlertsDone(1), m.safetyCenterDone(1), *warnings)
	}
}
