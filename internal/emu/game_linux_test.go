//go:build linux && amd64

package emu

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/bootcount"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestGamePresentationFollowsOneBoot(t *testing.T) {
	const boot = "837ac436-d402-4b0f-b1af-7e17bcf1365a"
	t.Setenv("DISPLAY", ":1")
	oldBoot, oldGuest, oldCount := startBootedStep, appGuestOf, startCountBoot
	t.Cleanup(func() { startBootedStep, appGuestOf, startCountBoot = oldBoot, oldGuest, oldCount })
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Root: r, Log: logx.Nop()}
	q, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok || q.Created == 0 {
		t.Fatal("missing test identity")
	}
	opt := StartOptions{Game: true, Window: true, Launch: &AppTarget{Package: "com.example.game"}}
	for _, mode := range []string{"cold window error", "late window error", "attach error", "launch error", "boot error", "missing app", "stale process", "unknown boot", "reboot", "reboot during launch", "reboot and cancel", "reuse without evidence", "watch", "success"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			watched := false
			reuse := mode == "reuse without evidence" || mode == "attach error"
			count := 0
			startCountBoot = func(func() (bootcount.Boot, bool)) { count++ }
			opt := opt
			opt.WaitGame = mode == "watch" || strings.HasSuffix(mode, "error")
			startBootedStep = func(_ *Manager, ctx context.Context, i int, o StartOptions) (*StartResult, error) {
				if _, err := m.Start(ctx, i, opt); errs.CodeOf(err) != errs.Busy {
					t.Fatal("concurrent launch", err)
				}
				switch mode {
				case "boot error":
					return nil, context.Canceled
				case "launch error":
					return nil, errs.New(errs.LaunchFailed, "emulator")
				case "attach error":
					return nil, gameWindowError()
				case "cold window error":
					return &StartResult{Launched: true, qemu: q}, gameWindowError()
				}
				identity := q
				if mode == "stale process" {
					identity.Created++
				}
				id := boot
				if mode == "unknown boot" {
					id = ""
				}
				return &StartResult{Launched: !reuse, qemu: identity, gameBootID: id, gameWindowReady: !strings.HasSuffix(mode, "error")}, nil
			}
			appGuestOf = func(*Manager, int) appGuest {
				if strings.HasSuffix(mode, "error") {
					t.Fatal("opened app after boot or presentation error")
				}
				return appGuest{Shell: func(_ context.Context, command string, _ time.Duration) adb.Result {
					if strings.Contains(command, "modavd-game-end") && !strings.Contains(command, "dumpsys window windows") {
						if !opt.WaitGame {
							t.Fatal("watching without opt-in")
						}
						if held, err := host.ExclusiveLockHeld(m.lockPath(2, "game")); held || err != nil {
							t.Fatal("holding the launch lock while watching", err)
						}
						watched = true
						return adb.Result{Out: "boot: cb6cb53e-ba6a-4e53-95ce-fae5e92d047b\nmodavd-game-end\n"}
					}

					if mode == "stale process" || mode == "unknown boot" {
						t.Fatal("guest contacted after process replacement")
					}
					switch {
					case strings.HasSuffix(command, "pm path com.example.game"):
						if mode == "missing app" {
							return adb.Result{Code: 1}
						}
						return adb.Result{Out: "package:/data/app/com.example.game/base.apk\n"}
					case strings.Contains(command, "modavd-game-end"):
						if reuse {
							return adb.Result{Code: 1}
						}
						if mode == "reboot" {
							return adb.Result{Out: "boot: cb6cb53e-ba6a-4e53-95ce-fae5e92d047b\nmodavd-game-end\n"}
						}
						return adb.Result{Out: "boot: " + boot + "\npid: 42\ntop: topResumedActivity=ActivityRecord{ab u0 com.example.game/.Main t7}\nmodavd-activity-complete\nWindow #2 Window{de u0 com.example.game/.Main}:\nmOwnerUid=30 package=com.example.game appop=NONE\nmAttrs={(0,0) ty=BASE_APPLICATION fmt=OPAQUE\nmDrawState=HAS_DRAWN\nisOnScreen=true\nisVisible=true\nmodavd-window-complete\nmodavd-game-end\n"}
					case strings.Contains(command, "pidof com.example.game"):
						if mode == "reboot and cancel" {
							cancel()
						}
						if mode == "reboot during launch" || mode == "reboot and cancel" {
							return adb.Result{Code: 75, Out: "modavd-game-boot-changed cb6cb53e-ba6a-4e53-95ce-fae5e92d047b\n"}
						}
						return adb.Result{Out: "pid: 42\ntop: topResumedActivity=ActivityRecord{ab u0 com.example.game/.Main t7}\n"}
					default:
						t.Fatalf("unexpected guest action %s", command)
						return adb.Result{}
					}
				}}
			}
			res, err := m.Start(ctx, 2, opt)
			switch mode {
			case "boot error":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case "cold window error", "late window error", "attach error", "launch error", "stale process", "unknown boot":
				if errs.CodeOf(err) != errs.LaunchFailed {
					t.Fatal(err)
				}
			case "reboot during launch", "reboot and cancel":
				if err != nil || res.App.OK || res.App.Code != errs.LaunchFailed || res.Game == nil || !res.Game.Interrupted || res.Game.End != "rebooted" {
					t.Fatal(mode, res, err)
				}
			case "reuse without evidence":
				if err != nil || !res.App.OK || res.Game == nil || res.Game.Window != "unavailable" {
					t.Fatal(mode, res, err)
				}
			case "watch", "reboot":
				if err != nil || res.Game == nil || res.Game.End != "rebooted" || res.Game.Interrupted == opt.WaitGame || watched != opt.WaitGame || (res.Game.Window == "drawn") != opt.WaitGame {
					t.Fatal(mode, res, err)
				}
			case "missing app":
				if err != nil || res.App.Code != errs.AppNotInstalled || res.Game != nil {
					t.Fatal(res, err)
				}
			default:
				if err != nil || !res.App.OK || res.Game == nil || res.Game.Window != "drawn" {
					t.Fatal(res, err)
				}
			}
			// Early presentation failure doesn't establish a boot outcome.
			// Losing the window after Android is ready still counts that boot.
			want := 1
			if reuse || mode == "cold window error" || mode == "boot error" {
				want = 0
			}
			if count != want {
				t.Fatalf("boot count %d, want %d", count, want)
			}
			if held, err := host.ExclusiveLockHeld(m.lockPath(2, "game")); held || err != nil {
				t.Fatal("leaked game lock", err)
			}
		})
	}
}

func TestGameWithoutX11(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	if GameSessionsSupported() {
		t.Fatal("Wayland alone cannot run Fishtank")
	}
	_, err := (&Manager{}).Start(t.Context(), 0, StartOptions{Window: true, Game: true, WaitGame: true, Launch: &AppTarget{Package: "com.example.game"}})
	if errs.CodeOf(err) != errs.Unsupported {
		t.Fatal(err)
	}
}
