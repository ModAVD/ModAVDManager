package provision

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestSetupOptionalMTLifecycle(t *testing.T) {
	for _, name := range []string{"off", "success", "install-error", "cancel", "verify-error", "boot-error"} {
		t.Run(name, func(t *testing.T) {
			const i = 3
			r := &root.Root{Dir: t.TempDir()}
			if err := os.MkdirAll(r.AvdHome(), 0755); err != nil {
				t.Fatal(err)
			}
			if name != "off" {
				if err := r.EditInstanceMeta(i, func(meta *jsonord.Obj) error { meta.Set(avd.CreationMTKey, jsonord.NewBool(true)); return nil }); err != nil {
					t.Fatal(err)
				}
			}
			a := Attempt{Root: r, Held: func(int) bool { return true }, LockStop: func(ctx context.Context, i int) (*host.FileLock, error) {
				l, ok, err := host.TryLock(filepath.Join(r.Dir, "stop.lock"))
				if err != nil || !ok {
					t.Fatalf("stop lock %v %v", ok, err)
				}
				return l, nil
			}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := []string{}
			events := []contract.Progress{}
			call := func(k string) {
				t.Helper()
				calls = append(calls, k)
				if a.Recorded(i) != Creating {
					t.Fatal("not inside creating state")
				}
			}
			fx := SetupEffects{
				Plan: func() SetupPlan { return SetupPlan{Engine: engine.Classic} },
				Boot: func(ctx context.Context, _ bool, _ time.Duration, progress func(contract.Progress)) (string, error) {
					call("boot")
					progress(contract.Progress{Step: "launch"})
					if name == "boot-error" {
						return "", errs.New(errs.LaunchFailed, "fixture")
					}
					progress(contract.Progress{Step: "done"})
					return "", nil
				},
				Verify: func(ctx context.Context, _ bool) error {
					call("verify")
					if name == "verify-error" {
						return errs.New(errs.NotReady, "fixture")
					}
					return nil
				},
				Stop: func(ctx context.Context) error {
					call("stop")
					if ctx.Err() != nil {
						t.Fatal("cleanup inherited canceled context")
					}
					if name != "off" && !avd.CreationNeedsMT(r, i) {
						t.Fatal("lost pending option before verified stop")
					}
					return nil
				},
				KeepRunningOnError: func(error) bool { return false },
				CurrentBootLog:     func() string { return "" },
				NewestLog:          func(time.Time) string { return "" },
				Complete: func(context.Context) error {
					calls = append(calls, "complete")
					if a.Recorded(i) != "" || avd.CreationNeedsMT(r, i) {
						t.Fatal("completed with pending creation")
					}
					return nil
				},
			}
			if name != "off" {
				fx.PreinstallMT = func(ctx context.Context) error {
					call("install")
					if !avd.CreationNeedsMT(r, i) {
						t.Fatal("missing selected option")
					}
					switch name {
					case "install-error":
						return errs.New(errs.Internal, "fixture")
					case "cancel":
						cancel()
						return contract.CtxErr(ctx)
					}
					return nil
				}
			}
			setup := Setup{Attempt: a, Progress: ProgressStore{Root: r, Log: logx.Nop(), WriteAtomic: func(p string, d []byte, _ string) error { return os.WriteFile(p, d, 0600) }}, Log: logx.Nop()}
			err := setup.Run(ctx, SetupRequest{Index: i, Progress: func(p contract.Progress) { events = append(events, p) }}, fx)
			want := []string{"boot", "verify", "install", "stop"}
			switch name {
			case "off":
				want = []string{"boot", "verify", "stop", "complete"}
			case "success":
				want = append(want, "complete")
			case "verify-error":
				want = []string{"boot", "verify", "stop"}
			case "boot-error":
				want = []string{"boot", "stop"}
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("order=%v want=%v", calls, want)
			}
			good := name == "off" || name == "success"
			if good != (err == nil) {
				t.Fatalf("state=%q err=%v", a.Recorded(i), err)
			}
			if !good && (a.Recorded(i) != Failed || !avd.CreationNeedsMT(r, i)) {
				t.Fatal("failed creation lost its requested install")
			}
			if name == "cancel" && errs.CodeOf(err) != errs.Canceled {
				t.Fatalf("cancel code %v", err)
			}
			stages := 0
			last := 0
			for _, ev := range events {
				if ev.Step == "preinstall_mt" {
					stages++
					if ev.CreateETA != (contract.CreateETA{}) || ev.Remaining != 0 {
						t.Fatal("invented APK transfer ETA")
					}
				}
				if ev.Done < last {
					t.Fatalf("progress regressed %d -> %+v", last, ev)
				}
				if !good && ev.Step == "done" {
					t.Fatal("failed creation reported complete")
				}
				last = ev.Done
			}
			if wantInstall := slices.Contains(calls, "install"); wantInstall != (stages == 1) {
				t.Fatalf("install stage count=%d", stages)
			}
			if _, err := os.Stat(setup.Progress.Path(i)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("left progress: %v", err)
			}
		})
	}
}
