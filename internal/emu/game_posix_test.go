//go:build (darwin && arm64 && cgo) || (linux && amd64)

package emu

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestGamePresentationFollowsOneBoot(t *testing.T) {
	const boot = "837ac436-d402-4b0f-b1af-7e17bcf1365a"
	oldBoot, oldGuest, oldActivate := startBootedStep, appGuestOf, requestGameActivation
	t.Cleanup(func() { startBootedStep, appGuestOf, requestGameActivation = oldBoot, oldGuest, oldActivate })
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
	for _, mode := range []string{"boot error", "missing app", "stale process", "unknown boot", "reboot", "reboot during launch", "reboot and cancel", "reuse without evidence", "watch", "success"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			gate := ""
			watched, activated := false, false
			reuse := mode == "reuse without evidence"
			requestGameActivation = func(p host.Process) bool {
				if !reuse || p.PID != q.PID || p.Created != q.Created || activated {
					t.Fatal("unexpected activation", p)
				}
				activated = true
				return false
			}
			opt := opt
			opt.WaitGame = mode == "watch"
			checkHeld := func() {
				t.Helper()
				if runtime.GOOS == "linux" || reuse {
					if gate != "" {
						t.Fatal("unexpected Classic lock")
					}
					return
				}
				if held, err := host.ExclusiveLockHeld(gate); err != nil || !held {
					t.Fatal("missing hold", held, err)
				}
			}
			startBootedStep = func(_ *Manager, ctx context.Context, i int, o StartOptions) (*StartResult, error) {
				if !reuse {
					gate = o.gameGate()
					if gate != o.gameGate() {
						t.Fatal("created two gates")
					}
				}
				checkHeld()
				if _, err := m.Start(ctx, i, opt); errs.CodeOf(err) != errs.Busy {
					t.Fatal("concurrent launch", err)
				}
				if mode == "boot error" {
					return nil, context.Canceled
				}
				identity := q
				if mode == "stale process" {
					identity.Created++
				}
				id := boot
				if mode == "unknown boot" {
					id = ""
				}
				return &StartResult{Launched: !reuse, qemu: identity, gameBootID: id}, nil
			}
			appGuestOf = func(*Manager, int) appGuest {
				return appGuest{Shell: func(_ context.Context, command string, _ time.Duration) adb.Result {
					if strings.Contains(command, "modavd-game-end") && !strings.Contains(command, "dumpsys window windows") {
						if !opt.WaitGame {
							t.Fatal("watching without opt-in")
						}
						if held, err := host.ExclusiveLockHeld(m.lockPath(2, "game")); held || err != nil {
							t.Fatal("holding the launch lock while watching", err)
						}
						if gate != "" {
							if _, err := os.Stat(gate); !errors.Is(err, os.ErrNotExist) {
								t.Fatal("holding the window while watching")
							}
						}
						watched = true
						return adb.Result{Out: "boot: cb6cb53e-ba6a-4e53-95ce-fae5e92d047b\nmodavd-game-end\n"}
					}
					checkHeld()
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
			case "stale process", "unknown boot":
				if errs.CodeOf(err) != errs.LaunchFailed {
					t.Fatal(err)
				}
			case "reboot during launch", "reboot and cancel":
				if err != nil || res.App.OK || res.App.Code != errs.LaunchFailed || res.Game == nil || !res.Game.Interrupted || res.Game.End != "rebooted" {
					t.Fatal(mode, res, err)
				}
			case "reuse without evidence":
				if err != nil || !res.App.OK || res.Game == nil || res.Game.Window != "unavailable" || !res.Game.ActivationFailed || !activated {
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
			if gate != "" {
				if _, err := os.Stat(gate); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("leaked presentation gate", err)
				}
			}
			if held, err := host.ExclusiveLockHeld(m.lockPath(2, "game")); held || err != nil {
				t.Fatal("leaked game lock", err)
			}
		})
	}
}
