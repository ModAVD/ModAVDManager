//go:build windows

package emu

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

func TestBootTimingNextStart(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rounds int
		fail   bool
	}{
		{"single", 1, false}, {"two cold rounds", 2, false}, {"after-boot failure", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			// The copied fixture server is already running on its own port;
			// the inert sleepers must not inherit the fake client mode.
			t.Setenv(fakeAdbEnv, "")
			m := New(r, nil)
			noQemuProcesses(t)
			i := nextInstance(t, m)
			writeTestFile(t, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd", "modavd.toml"), "[guest]\nnext_kernelsu = \"off\"\n")
			if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
				t.Fatal(err)
			}
			m.recordNextDebloatVersion(i)
			var standins []host.Process
			for n := 0; n < tc.rounds; n++ {
				q, _ := startSleeper(t)
				standins = append(standins, q)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			const private = "fixture-private-guest-output"
			m.ADB.Exec = func(ctx context.Context, args []string, out, errOut io.Writer) int {
				if tc.fail && strings.Contains(strings.Join(args, " "), "REQUEST_INSTALL_PACKAGES") {
					fmt.Fprintln(out, private)
					cancel()
					return 1
				}
				return fakeAdbInProcess(ctx, args, out, errOut)
			}
			current := host.Process{}
			find := func(*Manager, int) (host.Process, bool, error) { return current, current.PID != 0, nil }
			withVar(t, &startFindQemu, find)
			withVar(t, &waitBootFindQemu, find)
			withVar(t, &qemuScan, func([]int) map[int]host.Process {
				if current.PID == 0 {
					return nil
				}
				return map[int]host.Process{i: current}
			})
			withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) {
				return true, true
			})
			withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) { return true, testBootA, false })
			withVar(t, &startPrepareLaunch, func(_ *Manager, _ context.Context, _ *avd.Instance, _ instsettings.Settings, _ bool, _ ...string) (*launchPlan, error) {
				return &launchPlan{engine: engine.Next, args: []string{"-no-window"}, logPath: filepath.Join(m.Root.LogsDir(), "offline-launch.log")}, nil
			})
			spawns, stopped := 0, 0
			withVar(t, &spawnBootProcess, func(exe string, _ []string, _ host.StartOptions) (host.Process, error) {
				if exe != launcherExe(m.Root, engine.Next) || spawns >= len(standins) {
					t.Fatal("unexpected boot process")
				}
				current = standins[spawns]
				spawns++
				return current, nil
			})
			withVar(t, &stopOpsOf, func(_ *Manager, _ context.Context, idx int, got host.Process) stopOps {
				if idx != i || got != standins[0] || tc.rounds != 2 {
					t.Fatalf("unexpected stop for instance %d", idx)
				}
				stopped++
				return (&stopFake{syncOK: true, onGraceful: func() { current = host.Process{} }}).ops()
			})
			withVar(t, &startInstanceStep, func(mm *Manager, ctx context.Context, inst *avd.Instance, opt StartOptions, t0 time.Time) (*StartResult, error) {
				res, err := mm.start(ctx, inst, opt, t0)
				if tc.rounds == 2 && spawns == 1 && err == nil && res != nil {
					// Stand in for a staged module that requests a restart; the
					// real Start, coldRestart and both launch/wait paths run.
					bootTiming(ctx).planRound("next-service-payload")
					res.nextRestart = true
				}
				return res, err
			})
			res, err := m.Start(ctx, i, StartOptions{NoBridge: true, Timeout: time.Minute})
			if tc.fail {
				if errs.CodeOf(err) != errs.Canceled {
					t.Fatalf("after-boot error = %v", err)
				}
			} else if err != nil || res == nil || !res.Launched {
				t.Fatalf("start result: %+v, %v", res, err)
			}
			if spawns != tc.rounds || stopped != tc.rounds-1 {
				t.Fatalf("runtime behavior differs: spawns %d stops %d", spawns, stopped)
			}
			logPath := filepath.Join(m.Root.LogsDir(), root.AvdName(i)+"-boot-timing.log")
			data, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			log := string(data)
			want := []string{"round=0 phase=request start"}
			for round := 1; round <= tc.rounds; round++ {
				n := "round=" + strconv.Itoa(round) + " "
				reason := "initial"
				if round == 2 {
					reason = "next-service-payload"
				}
				appops := "ok"
				if tc.fail {
					appops = "error"
				}
				want = append(want, n+"phase=round start reason="+reason, n+"phase=launch start",
					n+"phase=launch return status=ok", n+"phase=wait-boot start", n+"phase=adb-first-answer observed",
					n+"phase=wait-boot return status=ok", n+"phase=after-boot start", n+"phase=appops-install-sources start", n+"phase=appops-install-sources return status="+appops)
			}
			if tc.fail {
				want = append(want, "phase=after-boot return status=error", "phase=request return ok=false")
			} else {
				want = append(want, "phase=request return ok=true")
			}
			remaining := log
			for _, token := range want {
				_, tail, ok := strings.Cut(remaining, token)
				if !ok {
					t.Fatalf("missing or out of order %q in %s", token, log)
				}
				remaining = tail
			}
			request := ""
			for _, line := range strings.Split(strings.TrimSpace(log), "\n") {
				fields := strings.Fields(line)
				if len(fields) < 6 {
					t.Fatalf("short trace event %q", line)
				}
				if _, err := time.Parse(time.RFC3339Nano, fields[0]); err != nil {
					t.Fatal(err)
				}
				if request == "" {
					request = fields[2]
				}
				if fields[2] != request {
					t.Fatal("nested cold boot lost its request correlation")
				}
			}
			for _, forbidden := range []string{private, "pid=", "port=", "-no-window", "phase=kernel-su", "phase=download-disk"} {
				if strings.Contains(log, forbidden) {
					t.Fatalf("trace records private data or skipped work: %q", forbidden)
				}
			}
		})
	}
}
