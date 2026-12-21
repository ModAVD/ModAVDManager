package hostlaunch

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

func TestSpawnUsesPreparedRuntimeAndMustObserveStopBeforeLaunch(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	plan := SpawnPlan{Engine: engine.Classic, Args: []string{"-no-window"}, Env: []string{"TEST_VAR=1"}, LogPath: filepath.Join(r.LogsDir(), "spawn.log")}
	var called []string
	fx := SpawnEffects{
		Executable: func(got *root.Root, k engine.Kind) string {
			if got != r || k != plan.Engine {
				t.Fatal(got, k)
			}
			called = append(called, "executable")
			return filepath.Join(r.Dir, "bin", "emulator")
		},
		Environment: func(got *root.Root, selected bool, k engine.Kind, i int, cache string, args ...string) ([]string, error) {
			if selected || got != r || k != plan.Engine || i != 3 || !slices.Equal(args, plan.Env) {
				t.Fatal(got, selected, k, i, args)
			}
			called = append(called, "environment")
			return args, nil
		},
		Stopped: func() bool { called = append(called, "stop"); return true },
		Start: func(string, []string, host.StartOptions) (host.Process, error) {
			t.Fatal("received a stop before spawn")
			return host.Process{}, nil
		},
	}
	_, err := Spawn(t.Context(), r, 3, plan, fx)
	if !errors.Is(err, emuboot.ErrStopped) || !slices.Equal(called, []string{"executable", "environment", "stop"}) {
		t.Fatalf("spawn order %v; error %v", called, err)
	}
}
