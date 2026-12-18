package window

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

func TestWindowRecordVerification(t *testing.T) {
	var tests = []struct {
		name          string
		pid           uint32
		created       uint64
		consoleOffset int
		ok            bool
	}{
		{"current", 123, 456, 0, true}, {"reused pid", 123, 999, 0, false}, {"other console", 123, 456, 1, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := root.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err = os.MkdirAll(r.AvdHome(), 0o755); err != nil {
				t.Fatal(err)
			}
			i := 3
			p := host.Process{PID: tc.pid, Created: tc.created}
			ops := ProcessOps{
				Find:  func(uint32) (host.Process, bool) { return p, true },
				Image: func(host.Process) (string, error) { return Exe(r), nil },
				Command: func(host.Process) ([]string, error) {
					return Args(root.AvdName(i), r.Ports().Console(i)+tc.consoleOffset, r.AdbServerPort()), nil
				},
			}
			svc := NewProc(Dependencies{Root: r, WriteAtomic: func(p string, b []byte, _ string) error { return os.WriteFile(p, b, 0o644) }}, ops, 0, 0)
			if err = svc.Write(i, windowrec.Record{PID: 123, Created: 456, Engine: string(engine.Next)}); err != nil {
				t.Fatal(err)
			}
			if _, ok := svc.Find(i, nil); ok != tc.ok {
				t.Fatalf("verified=%v want %v", ok, tc.ok)
			}
		})
	}
}

func TestRuntimeEnvMaintainsOriginalPath(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in := []string{"PATH=earlier", "custom=unchanged", "Path=last"}
	out := RuntimeEnv(r, in)
	if !slices.Equal(in, []string{"PATH=earlier", "custom=unchanged", "Path=last"}) {
		t.Fatalf("input changed: %v", in)
	}
	if out[0] != in[0] || out[1] != in[1] || !strings.HasSuffix(out[2], string(os.PathListSeparator)+"last") || !strings.Contains(out[2], filepath.Join(Dir(r), "lib64", "qt", "lib")) {
		t.Fatalf("runtime PATH: %v", out)
	}
}
