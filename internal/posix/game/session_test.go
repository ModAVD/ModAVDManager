package game

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/appctl"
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
		if got := track.observe(now.Add(time.Duration(step.second)*time.Second), step.sample); got != step.want {
			t.Fatalf("at %ds: %q, want %q", step.second, got, step.want)
		}
	}
	track = gameTracker{}
	if track.observe(now, unknown) != "" || track.observe(now.Add(30*time.Second), unknown) != "disconnected" {
		t.Fatal("an unresponsive guest must not be reported as a game exit")
	}
}

func gameReply(pkg string, pid string, windows string) adb.Result {
	return adb.Result{Out: "boot: " + testBoot + "\npid: " + pid + "\ntop: topResumedActivity=ActivityRecord{abcd u0 " + pkg + "/.Main t23}\n" + windows + "\nmodavd-game-end\n"}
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
