package shutdown

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"modavd/internal/emu/diag"
	"modavd/internal/host"
	"modavd/internal/logx"
)

func TestExecuteKeepsDifferentOrUnverifiedProcess(t *testing.T) {
	previous := host.Process{PID: 41, Created: 60}
	for _, tc := range []struct {
		name        string
		seen        host.Process
		wantUnknown uint32
	}{
		{"new pid", host.Process{PID: 42, Created: 60}, 0},
		{"reused pid", host.Process{PID: 41, Created: 61}, 0},
		{"unverified same pid", host.Process{PID: 41}, 41},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// No stop-side effects are present. An incorrectly admitted process
			// would panic before it could publish a receipt or construct operations.
			fx := StopEffects{Find: func() (host.Process, bool, error) { return tc.seen, true, nil }}
			got, err := Execute(t.Context(), logx.Nop(), StopRequest{Index: 1, Expected: &previous, Exact: true}, fx)
			if err != nil || got.Method != "kept" || got.UnverifiedPID != tc.wantUnknown || got.Process.PID != 0 {
				t.Fatalf("kept process: %+v %v", got, err)
			}
		})
	}
}

func TestExecutePublishesReceiptBeforeStoppingAndWithdrawsItOnError(t *testing.T) {
	qemu, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Skip("test process not inspectable")
	}
	for _, fail := range []bool{false, true} {
		var order []string
		failed := errors.New("cannot confirm process exit")
		fx := StopEffects{
			Find: func() (host.Process, bool, error) { return qemu, true, nil },
			PublishReceipt: func(p host.Process) bool {
				order = append(order, "record")
				if p.PID != qemu.PID || p.Created != qemu.Created {
					t.Fatalf("receipt changed the selected process: %v", p)
				}
				return true
			},
			RemoveReceipt: func() { order = append(order, "withdraw") },
			Ops: func(ctx context.Context, p host.Process, tr *diag.ShutdownTrace) Ops {
				order = append(order, "operations")
				return Ops{
					Prepare: func() (string, string) { return "device", "" },
					Sync:    func(time.Duration) (bool, string) { return true, "" },
					ForceKill: func(time.Duration) error {
						order = append(order, "force")
						if fail {
							return failed
						}
						return nil
					},
				}
			},
		}
		got, err := Execute(t.Context(), logx.Nop(), StopRequest{Index: 1, Exact: true, Expected: &qemu, Force: true, Policy: DefaultPolicy()}, fx)
		want := []string{"record", "operations", "force"}
		if fail {
			want = append(want, "withdraw")
			if !errors.Is(err, failed) {
				t.Errorf("force failure: %v", err)
			}
		} else if err != nil || got.Method != "force" || !got.Synced || got.AdbState != "device" || got.Process.PID != qemu.PID {
			t.Errorf("stop result: %+v %v", got, err)
		}
		if !slices.Equal(order, want) {
			t.Errorf("side effect order = %v; want %v", order, want)
		}
	}
}
