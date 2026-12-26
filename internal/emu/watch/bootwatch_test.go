package watch

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestStartBootWatchMode(t *testing.T) {
	saved := Argv
	t.Cleanup(func() { Argv = saved })
	Argv = func(dir string, _ int, _ host.Process) ([]string, error) {
		return []string{"modavd", BootWatchArg, dir, "3", "4242", "17"}, nil
	}

	for _, kind := range []engine.Kind{engine.Classic, engine.Next} {
		if _, ok := engine.For(kind); !ok {
			continue
		}
		t.Run(string(kind), func(t *testing.T) {
			var logs logx.Collector
			var args []string
			s := &Service{
				Root: &root.Root{Dir: t.TempDir()},
				Log:  logx.New(logs.Sink()),
				SpawnBootProcess: func(_ string, argv []string, _ host.StartOptions) (host.Process, error) {
					args = argv
					return host.Process{}, errors.New("spawn failed")
				},
			}
			s.StartBootWatch(3, host.Process{PID: 4242, Created: 17}, kind)

			want := []string{BootWatchArg, s.Root.Dir, "3", "4242", "17"}
			warning := "开机守护没起来"
			if kind == engine.Next && root.CurrentPlatform().Windows() {
				want = append(want, OverlayOnlyArg)
				warning = "也不记录电脑的 CPU 和内存占用"
			}
			if !slices.Equal(args, want) {
				t.Errorf("watch args = %q, want %q", args, want)
			}
			if got := logs.Messages(); len(got) != 1 || !strings.Contains(got[0], warning) {
				t.Errorf("warnings = %q, want one containing %q", got, warning)
			}
		})
	}
}
