package provision

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestSetupPublishesOnlyVerifiedShutdown(t *testing.T) {
	for _, name := range []string{"ready", "stop-error", "boot-error", "verify-error", "recovery-needed", "resume-stop-error", "canceled-during-stop"} {
		t.Run(name, func(t *testing.T) {
			const index = 3
			r := &root.Root{Dir: t.TempDir()}
			if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
				t.Fatal(err)
			}
			nop := logx.Nop()
			attempt := Attempt{Root: r, Held: func(int) bool { return true },
				LockStop: func(ctx context.Context, i int) (*host.FileLock, error) {
					l, ok, err := host.TryLock(filepath.Join(r.Dir, "stop.lock"))
					if err != nil || !ok {
						t.Fatalf("stop lock: %v %v", ok, err)
					}
					return l, nil
				}}
			store := ProgressStore{Root: r, Log: nop, WriteAtomic: func(path string, data []byte, tag string) error {
				return os.WriteFile(path, data, 0o600)
			}}
			var order []string
			var events []contract.Progress
			checkActive := func(step string) {
				t.Helper()
				order = append(order, step)
				if got := attempt.Recorded(index); got != Creating {
					t.Fatalf("%s ran with state %q", step, got)
				}
			}
			recovery := errs.New(errs.NotReady, "retain guest for recovery")
			stopError := errs.New(errs.Timeout, "cannot verify shutdown")
			fx := SetupEffects{
				Plan: func() SetupPlan { checkActive("plan"); return SetupPlan{Engine: engine.Classic} },
				StopLeftover: func(context.Context) error {
					checkActive("leftover")
					return stopError
				},
				Boot: func(ctx context.Context, noBridge bool, limit time.Duration, progress func(contract.Progress)) (string, error) {
					checkActive("boot")
					if !noBridge || limit != bootTimeout {
						t.Fatalf("boot options: %v %v", noBridge, limit)
					}
					progress(contract.Progress{Step: "launch"})
					if name == "boot-error" {
						return "/test/emulator.log", errs.New(errs.LaunchFailed, "boot failed")
					}
					progress(contract.Progress{Step: "done"})
					return "/test/emulator.log", nil
				},
				Verify: func(context.Context, bool) error {
					checkActive("verify")
					if name == "verify-error" {
						return errs.New(errs.NotReady, "setup failed")
					}
					if name == "recovery-needed" {
						return recovery
					}
					return nil
				},
				Stop: func(ctx context.Context) error {
					checkActive("stop")
					prev, stop := events[len(events)-2], events[len(events)-1]
					percent, eta := store.Read(index)
					if stop.Step != "create_stop" || percent != stop.Percent() || eta != stop.CreateETA {
						t.Fatalf("stop event and progress file disagree: %+v, %d, %+v", stop, percent, eta)
					}
					if name == "boot-error" || name == "verify-error" {
						if prev.CreateETA.TotalMS == 0 || stop.Done != prev.Done || stop.Remaining != 0 || eta != (contract.CreateETA{}) {
							t.Fatalf("cleanup moved the bar or kept its clock: %+v -> %+v", prev, stop)
						}
					} else if eta.TotalMS == 0 {
						t.Fatal("normal shutdown lost its countdown")
					}
					if _, ok := ctx.Deadline(); !ok {
						t.Fatal("stop needs its own deadline")
					}
					if name == "stop-error" {
						return stopError
					}
					if name == "canceled-during-stop" {
						return attempt.RequestCancelLocked(index)
					}
					return nil
				},
				KeepRunningOnError: func(err error) bool { return errors.Is(err, recovery) },
				CurrentBootLog:     func() string { return "/test/emulator.log" },
				NewestLog:          func(time.Time) string { return "/test/previous.log" },
				Complete: func(context.Context) error {
					order = append(order, "complete")
					if got := attempt.Recorded(index); got != "" {
						t.Errorf("complete published with state %q", got)
					}
					return nil
				},
			}
			err := (Setup{Attempt: attempt, Progress: store, Log: nop}).Run(t.Context(), SetupRequest{
				Index: index, Resume: name == "resume-stop-error",
				Progress: func(ev contract.Progress) { events = append(events, ev) },
			}, fx)
			want := []string{"plan", "boot", "verify", "stop", "complete"}
			switch name {
			case "ready":
				if err != nil {
					t.Fatal(err)
				}
			case "boot-error":
				want = []string{"plan", "boot", "stop"}
			case "stop-error", "canceled-during-stop", "verify-error":
				want = want[:4]
				if name == "canceled-during-stop" && errs.CodeOf(err) != errs.Canceled {
					t.Fatalf("late cancellation is not an ordinary failure: %v", err)
				}
			case "recovery-needed":
				want = want[:3]
			case "resume-stop-error":
				want = []string{"leftover"}
			}
			if name != "ready" && (err == nil || attempt.Recorded(index) != Failed) {
				t.Fatalf("failure was not persisted: %v, state=%q", err, attempt.Recorded(index))
			}
			if !slices.Equal(order, want) {
				t.Errorf("order %v; want %v", order, want)
			}
			if attempt.Canceled(index) {
				t.Error("cancel marker not removed when workflow ended")
			}
			if _, err := os.Stat(store.Path(index)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("progress was not removed: %v", err)
			}
		})
	}
}
