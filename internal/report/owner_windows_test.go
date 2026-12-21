package report

import (
	"os"
	"testing"
)

// This test process: opened, the same account as itself, elevation read. Pid 0 (the idle process) and a pid that is no
// process cannot be opened.
func TestWinHostProcessOwner(t *testing.T) {
	h := &winHost{}
	me := h.ProcessOwner(uint32(os.Getpid()))
	if !me.Opened || me.Who != OwnerSelf || !me.ElevationKnown {
		t.Errorf("own process: %+v", me)
	}
	if o := h.ProcessOwner(0); o.Opened {
		t.Errorf("pid 0 opened: %+v", o)
	}
	if o := h.ProcessOwner(0xFFFFFFF0); o.Opened {
		t.Errorf("a pid that does not exist opened: %+v", o)
	}
}
