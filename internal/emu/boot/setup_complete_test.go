package boot

import (
	"errors"
	"os"
	"testing"

	"modavd/internal/host"
)

// TestQemuAfterSetup: a process the scan no longer finds is gone only when its own PID + creation time check says so
// (a failed snapshot is no exit).
func TestQemuAfterSetup(t *testing.T) {
	self, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok || self.Created == 0 {
		t.Fatal("cannot read our own process")
	}
	other := host.Process{PID: 99, Created: 1}
	if p, gone := qemuAfterSetup(other, self, true); !gone || p != other {
		t.Errorf("different process: %+v %v", p, gone)
	}
	if p, gone := qemuAfterSetup(host.Process{}, self, true); gone || p != self {
		t.Errorf("first identified by the later scan: %+v %v", p, gone)
	}
	if p, gone := qemuAfterSetup(self, host.Process{}, false); gone || p != self {
		t.Errorf("snapshot missed a live one: %+v %v", p, gone)
	}
	reused := self
	reused.Created++ // our PID with another creation time: that process has exited
	if p, gone := qemuAfterSetup(reused, self, true); !gone || p != reused {
		t.Errorf("reused PID: %+v %v", p, gone)
	}
	if p, gone := qemuAfterSetup(reused, host.Process{}, false); !gone || p != reused {
		t.Errorf("exited: %+v %v", p, gone)
	}
	if _, gone := qemuAfterSetup(host.Process{}, host.Process{}, false); !gone {
		t.Error("no process at all is not gone")
	}
}

func TestCompleteDoesNotPublishWhenReceiptFails(t *testing.T) {
	q := host.Process{PID: 11, Created: 5}
	fail := errors.New("receipt unavailable")
	err := Complete(host.Process{}, Completion{}, CompletionEffects{
		Find: func() (host.Process, bool, error) { return q, true, nil },
		Pinned: func(p host.Process, updated bool) {
			if p.PID != q.PID || !updated {
				t.Fatal(p, updated)
			}
		},
		RemoveMarker:       func() {},
		WaitStorage:        func() bool { return false },
		CheckStillRunning:  func() error { return nil },
		StorageUnavailable: func() error { return nil },
		VerifyServices:     func() error { return fail },
		PublishReady:       func(host.Process) { t.Fatal("receipt failure published ready") },
	})
	if !errors.Is(err, fail) {
		t.Fatal(err)
	}
}
