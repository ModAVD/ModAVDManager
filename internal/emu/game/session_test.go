package game

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/appctl"
	"modavd/internal/errs"
)

const testBoot = "2b4af07d-7489-4087-8159-231d46caa2ac"

const sampleWindow = `
  Window #3 Window{ad10 u0 com.example.game/.Main}:
    mOwnerUid=10201 showForAllUsers=false package=com.example.game appop=NONE
    mAttrs={(0,0)(fillxfill) ty=BASE_APPLICATION fmt=OPAQUE
    mHasSurface=true isReadyForDisplay()=true
      mDrawState=HAS_DRAWN       mLastHidden=false
    isOnScreen=true
    isVisible=true
`

func TestGameWindowRequiresOneDrawnVisibleAppWindow(t *testing.T) {
	for _, tc := range []struct {
		name, windows string
		want          bool
	}{
		{"visible", sampleWindow, true},
		{"wrapped attributes", strings.Replace(sampleWindow, " ty=", "\n        ty=", 1), true},
		{"wrapped splash", strings.Replace(sampleWindow, " ty=BASE_APPLICATION", "\n        ty=APPLICATION_STARTING", 1), false},
		{"type last", strings.ReplaceAll(sampleWindow, " ty=BASE_APPLICATION fmt=OPAQUE", " ty=BASE_APPLICATION}"), true},
		{"unrelated first", strings.ReplaceAll(sampleWindow, "com.example.game", "com.other") + sampleWindow, true},
		{"title alone", strings.ReplaceAll(sampleWindow, "package=com.example.game", "package=com.example.game.extra"), false},
		{"splash", strings.ReplaceAll(sampleWindow, "ty=BASE_APPLICATION", "ty=APPLICATION_STARTING"), false},
		{"not drawn", strings.ReplaceAll(sampleWindow, "HAS_DRAWN", "DRAW_PENDING"), false},
		{"not visible", strings.ReplaceAll(sampleWindow, "isVisible=true", "isVisible=false"), false},
		{"different windows", strings.ReplaceAll(sampleWindow, "HAS_DRAWN", "DRAW_PENDING") + strings.ReplaceAll(sampleWindow, "com.example.game", "com.other"), false},
		{"partial dump", strings.Split(sampleWindow, "mDrawState")[0], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := drawnWindow(tc.windows, "com.example.game"); got != tc.want {
				t.Fatalf("drawn = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestPresentInterruptsForegroundPoll(t *testing.T) {
	for _, end := range []string{"rebooted", "stopped", "canceled"} {
		t.Run(end, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			alive := true
			g := Session{BootID: testBoot, Alive: func() bool { return alive }}
			g.Shell = func(context.Context, string, time.Duration) adb.Result {
				switch end {
				case "stopped":
					alive = false
				case "rebooted":
					cancel() // The reboot evidence must take precedence.
					return adb.Result{Code: 75, Out: bootChanged + " ce8c4edd-1732-48fb-8084-530125ba44d8"}
				case "canceled":
					cancel()
				}
				return adb.Result{}
			}
			target := appctl.AppTarget{Package: "com.example.game"}
			app, result := g.Present(ctx, target, func(launch context.Context, shell Shell) *appctl.AppLaunch {
				shell(launch, "pm path "+target.Package, time.Second)
				if launch.Err() == nil {
					t.Fatal("foreground poll still running")
				}
				return &appctl.AppLaunch{OK: true, State: appctl.AppAlreadyRunning}
			})
			want := errs.LaunchFailed
			if end == "canceled" {
				want = errs.Canceled
			}
			if app.OK || app.Code != want || app.State != "" || result == nil || !result.Interrupted || result.End != end || result.Window != "unavailable" {
				t.Fatalf("app %+v, session %+v", app, result)
			}
		})
	}
}

func TestConfirmedEndWinsOverCancellation(t *testing.T) {
	for _, want := range []string{"stopped", "rebooted"} {
		for _, wait := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			alive := true
			g := Session{BootID: testBoot, Alive: func() bool { return alive }}
			g.Shell = func(context.Context, string, time.Duration) adb.Result {
				alive = want != "stopped"
				cancel()
				return adb.Result{Out: "boot: ce8c4edd-1732-48fb-8084-530125ba44d8\nmodavd-game-end\n"}
			}
			target := appctl.AppTarget{Package: "com.example.game"}
			var end string
			if wait {
				end = g.WaitExit(ctx, target)
			} else {
				end = g.AwaitWindow(ctx, target).End
			}
			cancel()
			if end != want {
				t.Fatalf("watch=%t, got %s, want %s", wait, end, want)
			}
		}
	}
}

func TestGameExitRequiresContinuousEvidence(t *testing.T) {
	now := time.Unix(123, 0)
	track := gameTracker{}
	for _, step := range []struct {
		second int
		sample presence
		want   string
	}{
		{0, absent, ""}, {5, absent, ""}, {10, absent, ""}, {12, unknown, ""},
		{14, absent, ""}, {21, running, ""}, // login activity, game process alive
		{22, absent, ""}, {65, absent, ""}, // no samples while host was suspended
		{70, absent, ""}, {75, absent, ""}, {77, absent, "exited"},
	} {
		at := now.Add(time.Duration(step.second) * time.Second)
		if got := track.observe(at, at, step.sample); got != step.want {
			t.Fatalf("at %ds: %q, want %q", step.second, got, step.want)
		}
	}
	track = gameTracker{}
	for _, sec := range []int{0, 5, 10, 15, 20, 25, 90, 95, 100, 105, 110, 115, 120} {
		at := now.Add(time.Duration(sec) * time.Second)
		got := track.observe(at, at, unknown)
		if (sec == 120 && got != "disconnected") || (sec != 120 && got != "") {
			t.Fatalf("unknown at %ds after suspend: %q", sec, got)
		}
	}
	// Slow probes and scheduling overhead can stretch a normal polling
	// cycle. Only the gap before the probe should reset the counter.
	for _, state := range []presence{absent, unknown} {
		track = gameTracker{}
		want := map[presence]string{absent: "exited", unknown: "disconnected"}[state]
		for i := 0; i < 10; i++ {
			start := now.Add(time.Duration(i) * 9 * time.Second)
			if end := track.observe(start, start.Add(7*time.Second), state); end != "" {
				if end != want || i < 3 {
					t.Fatalf("slow sample %d: %q", i, end)
				}
				break
			}
			if i == 9 {
				t.Fatalf("slow probes never reached %s", want)
			}
		}
	}
}

func gameReply(pkg string, pid string, windows string) adb.Result {
	return adb.Result{Out: "boot: " + testBoot + "\r\npid: " + pid + "\ntop: topResumedActivity=ActivityRecord{abcd u0 " + pkg + "/.Main t23}\nmodavd-activity-complete\n" + windows + "\nmodavd-window-complete\nmodavd-game-end\n"}
}

func TestGameWaitsForItsOwnWindowBeforeWatching(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		g := Session{
			BootID: testBoot,
			Alive:  func() bool { return true },
			Shell: func(ctx context.Context, cmd string, _ time.Duration) adb.Result {
				calls++
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("unbounded probe")
				}
				if calls <= 3 && !strings.Contains(cmd, "dumpsys window windows") {
					t.Fatal("window released early or did not check the frame")
				}
				switch calls {
				case 1:
					return gameReply("com.other", "321", sampleWindow)
				case 2:
					return gameReply("com.example.game", "321", "")
				case 3:
					return gameReply("com.example.game", "321", sampleWindow)
				}
				if calls != 4 || strings.Contains(cmd, "dumpsys window windows") {
					t.Fatal("unexpected post-launch probe")
				}
				r := gameReply("com.other", "", "")
				r.Out = strings.ReplaceAll(r.Out, testBoot, "ce8c4edd-1732-48fb-8084-530125ba44d8")
				return r
			},
		}
		target := appctl.AppTarget{Package: "com.example.game"}
		r := g.AwaitWindow(t.Context(), target)
		if r.Window != "drawn" || r.End != "" || calls != 3 {
			t.Fatal(r, calls)
		}
		if end := g.WaitExit(t.Context(), target); end != "rebooted" || calls != 4 {
			t.Fatal(end, calls)
		}
	})
}

func TestMissingOrLateEvidenceDoesNotReportDrawn(t *testing.T) {
	for _, tc := range []struct {
		name, end string
		alive     bool
		out       string
	}{
		{"stopped", "stopped", false, ""},
		{"timeout", "", true, ""},
		{"broken boot id", "", true, "boot: ---\npid: 77\ntop: topResumedActivity=null\nmodavd-game-end\n"},
		{"truncated", "", true, "boot: " + testBoot + "\npid: 77\ntop: topResumedActivity=ActivityRecord{ab u0 com.example.game/.Main t1}\n" + sampleWindow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				session := Session{BootID: testBoot, Alive: func() bool { return tc.alive }}
				session.Shell = func(ctx context.Context, _ string, _ time.Duration) adb.Result {
					if !tc.alive {
						t.Fatal("queried a stopped instance")
					}
					if tc.out != "" {
						return adb.Result{Out: tc.out}
					}
					<-ctx.Done()
					return gameReply("com.example.game", "10", sampleWindow)
				}
				r := session.AwaitWindow(t.Context(), appctl.AppTarget{Package: "com.example.game"})
				if r.Window == "drawn" || r.End != tc.end {
					t.Fatal("bad result", r)
				}
				if tc.alive && time.Since(start) != 5*time.Second {
					t.Fatal("readiness deadline", time.Since(start))
				}
			})
		})
	}
}

func TestGameNeverUsesAnInvalidTargetOrMissingBoot(t *testing.T) {
	for _, tc := range []struct{ target, boot string }{
		{"com.example.game", ""}, {"com.example.game", "bogus"}, {"com.example.game;exit", testBoot},
	} {
		g := Session{BootID: tc.boot}
		target := appctl.AppTarget{Package: tc.target}
		if r := g.AwaitWindow(t.Context(), target); r.Window != "unavailable" || g.WaitExit(t.Context(), target) != "disconnected" {
			t.Fatal(r)
		}
	}
}

func TestWatchCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g := Session{BootID: testBoot, Alive: func() bool { return true }}
	g.Shell = func(ctx context.Context, _ string, _ time.Duration) adb.Result {
		cancel()
		return gameReply("com.example.game", "71", sampleWindow)
	}
	if end := g.WaitExit(ctx, appctl.AppTarget{Package: "com.example.game"}); end != "canceled" {
		t.Fatal(end)
	}
}

func TestLaunchGuardSharesOneGuestCommandAndRejectsLostIdentity(t *testing.T) {
	alive, calls := true, 0
	g := Session{BootID: testBoot, Alive: func() bool { return alive }}
	g.Shell = func(ctx context.Context, command string, timeout time.Duration) adb.Result {
		calls++
		if !strings.Contains(command, "/proc/sys/kernel/random/boot_id") || !strings.Contains(command, testBoot) ||
			!strings.Contains(command, "exit 75") || !strings.HasSuffix(command, "am start -n com.example.game/.Main") || timeout != 3*time.Second {
			t.Fatal("unguarded launch", command)
		}
		return adb.Result{}
	}
	launch := func() bool {
		return g.LaunchShell(t.Context(), "am start -n com.example.game/.Main", 3*time.Second).OK()
	}
	if !launch() {
		t.Fatal("valid launch rejected")
	}
	alive = false
	if launch() {
		t.Fatal("contacted a replacement process")
	}
	alive = true
	g.BootID = "invalid;other"
	if launch() || calls != 1 {
		t.Fatal("invalid boot id used in shell")
	}
}

func TestWaitExitUsesRealProbeIntervals(t *testing.T) {
	for _, tc := range []struct {
		name, end string
		after     time.Duration
	}{
		{"gone", "exited", 12 * time.Second},
		{"login", "exited", 22 * time.Second},
		{"missing pid", "disconnected", 30 * time.Second},
		{"transport", "disconnected", 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				g := Session{BootID: testBoot, Alive: func() bool { return true }}
				g.Shell = func(ctx context.Context, cmd string, _ time.Duration) adb.Result {
					if strings.Contains(cmd, "dumpsys window") {
						t.Fatal("watching window after launch")
					}
					r := gameReply("com.example.login", "", "")
					switch tc.name {
					case "login":
						if time.Since(start) == 8*time.Second {
							return gameReply("com.example.login", "56", "")
						}
					case "missing pid":
						r.Out = strings.ReplaceAll(r.Out, "pid: ", "")
					case "transport":
						r.Code = 1
					}
					return r
				}
				ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
				defer cancel()
				if got := g.WaitExit(ctx, appctl.AppTarget{Package: "com.example.game"}); got != tc.end || time.Since(start) != tc.after {
					t.Fatalf("end %q at %s, want %q at %s", got, time.Since(start), tc.end, tc.after)
				}
			})
		})
	}
}

func TestProbeRequiresSuccessfulDumpsAndUnderstandsNullTop(t *testing.T) {
	r := gameReply("com.example.game", "10", sampleWindow)
	full := r.Out
	g := Session{BootID: testBoot, Alive: func() bool { return true }, Shell: func(context.Context, string, time.Duration) adb.Result { return r }}
	for _, marker := range []string{"modavd-window-complete", "modavd-activity-complete"} {
		r.Out = strings.Replace(full, marker, "", 1)
		if s := g.probe(t.Context(), "com.example.game", true); s.presence != unknown || s.drawn {
			t.Fatalf("accepted partial %s: %+v", marker, s)
		}
	}
	r.Out = "boot: " + testBoot + "\npid: \ntop: topResumedActivity=null\nmodavd-activity-complete\nmodavd-game-end\n"
	if s := g.probe(t.Context(), "com.example.game", false); s.presence != absent {
		t.Fatalf("null top: %+v", s)
	}
}

func TestMultipleResumedActivitiesDoNotInventAnExit(t *testing.T) {
	g := Session{BootID: testBoot, Alive: func() bool { return true }}
	r := gameReply("com.example.game", "", sampleWindow)
	g.Shell = func(context.Context, string, time.Duration) adb.Result { return r }
	// A stale resumed entry from another display must not override the top.
	r.Out = strings.Replace(r.Out, "modavd-activity-complete", "top: mResumedActivity: ActivityRecord{ab u0 com.other/.Other t2}\nmodavd-activity-complete", 1)
	if s := g.probe(t.Context(), "com.example.game", true); !s.drawn {
		t.Errorf("lost top activity: %+v", s)
	}
	r.Out = strings.Replace(r.Out, "mResumedActivity: ", "topResumedActivity=", 1)
	if s := g.probe(t.Context(), "com.example.game", true); s.presence != unknown || s.drawn {
		t.Errorf("conflicting top records: %+v", s)
	}
}

func TestGuestDiagnosticsBeforeBootEvidence(t *testing.T) {
	const next = "639cee7b-b0dc-485e-9996-c8c159b4853f"
	g := Session{BootID: testBoot, Alive: func() bool { return true }}
	r := gameReply("com.example.game", "10", sampleWindow)
	g.Shell = func(context.Context, string, time.Duration) adb.Result { return r }
	warnings := "adb: warning: local diagnostic\r\nWarning: guest diagnostic\n"
	r.Out = warnings + r.Out
	if s := g.probe(t.Context(), "com.example.game", true); !s.drawn || s.presence != running {
		t.Errorf("lost complete observation after warning: %+v", s)
	}
	r.Out = strings.Replace(r.Out, testBoot, next, 1)
	if s := g.probe(t.Context(), "com.example.game", true); s.end != "rebooted" {
		t.Errorf("lost reboot after warning: %+v", s)
	}
	r.Out = "boot: invalid\n" + r.Out
	if s := g.probe(t.Context(), "com.example.game", true); s.end != "" || s.presence != unknown {
		t.Errorf("ignored conflicting boot evidence: %+v", s)
	}
	guard := bootChanged + " " + next
	if end := g.LaunchEnd(adb.Result{Code: 75, Out: warnings + guard + "\r\n"}); end != "rebooted" {
		t.Errorf("lost launch guard after warning: %q", end)
	}
	for _, out := range []string{"Warning: " + guard, guard + "\nextra", bootChanged + " " + testBoot + "\n" + guard} {
		if end := g.LaunchEnd(adb.Result{Code: 75, Out: out}); end != "" {
			t.Errorf("accepted unrelated diagnostic or duplicate evidence: %q", out)
		}
	}
}

func TestLaunchEndRequiresGuardEvidence(t *testing.T) {
	g := Session{BootID: testBoot, Alive: func() bool { return true }}
	for _, out := range []string{"am failed", bootChanged + " ", bootChanged + " invalid", bootChanged + " " + testBoot} {
		if end := g.LaunchEnd(adb.Result{Code: 75, Out: out}); end != "" {
			t.Fatal(out, end)
		}
	}
}
