//go:build darwin && arm64 && cgo

package watch

import (
	"os"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

func TestNativeWorkspaceDoesNotStartPathOnlyHelper(t *testing.T) {
	r, err := root.OpenWorkspaceDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.SDK(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.MetadataPath(), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	bound, err := r.WithProgram("workspace", strings.Repeat("a", 64), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := Argv
	t.Cleanup(func() { Argv = old })
	Argv = func(string, int, host.Process) ([]string, error) {
		t.Fatal("detached watch lost the native program")
		return nil, nil
	}
	s := Service{Root: bound}
	s.StartBootWatch(0, host.Process{PID: 40, Created: 100}, engine.Next)
}
