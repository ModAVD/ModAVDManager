package guesttune

import (
	"context"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/logx"
)

func TestNextUWBNeedsSavedSwitch(t *testing.T) {
	m := Service{Root: guestTuneTestRoot(t), Log: logx.New()}
	var calls int
	m.Shell = func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result {
		if _, ok := ctx.Deadline(); !ok || timeout <= 0 || i != 2 || cmd != disableNextUWB {
			t.Fatalf("unexpected shell call: instance %d, timeout %s, %q", i, timeout, cmd)
		}
		calls++
		switch calls {
		case 1:
			return adb.Result{Out: "Uwb is disabled\n"} // runtime status alone is inconclusive
		case 2:
			return adb.Result{Code: 1, Out: "saved"}
		case 3, 4:
			// A quick shutdown lost the first request. Only a subsequent
			// boot that finds the switch already off may record success.
			return adb.Result{Out: "requested\n"}
		default:
			return adb.Result{Out: "saved\r\n"}
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	m.SetupNextUWB(canceled, 2)
	if calls != 0 {
		t.Fatal("ran a guest command after cancellation")
	}
	for boot, wantCalls := range []int{1, 2, 3, 4, 5, 5} {
		m.SetupNextUWB(t.Context(), 2)
		done := contract.JSONTruthy(m.Root.InstanceMeta(2).Get("uwbDisabled"))
		if calls != wantCalls || done != (boot >= 4) {
			t.Fatalf("boot %d: calls=%d, recorded=%t", boot, calls, done)
		}
	}
}
