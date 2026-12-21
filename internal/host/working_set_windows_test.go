//go:build windows

package host

import (
	"errors"
	"os"
	"testing"
)

func TestTrimWorkingSet(t *testing.T) {
	// Use the test executable itself; do not trim another application.
	p, ok := FindProcess(uint32(os.Getpid()))
	if !ok || p.Created == 0 {
		t.Fatal("could not get test process identity")
	}

	for _, invalid := range []Process{{Created: p.Created}, {PID: p.PID}} {
		if err := TrimWorkingSet(invalid); err == nil {
			t.Fatalf("accepted incomplete identity: %+v", invalid)
		}
	}

	stale := p
	stale.Created++
	if err := TrimWorkingSet(stale); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("stale identity: got %v; want os.ErrProcessDone", err)
	}

	if err := TrimWorkingSet(p); err != nil {
		t.Fatalf("trim current test process: %v", err)
	}
}
