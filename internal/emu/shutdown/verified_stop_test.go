package shutdown

import (
	"context"
	"errors"
	"testing"
	"time"

	"modavd/internal/emu/diag"
	"modavd/internal/host"
	"modavd/internal/logx"
)

func TestVerifiedStopPrecedesLaunchingAndForce(t *testing.T) {
	refused := errors.New("identity not verified")
	for _, tc := range []struct {
		name            string
		starting, force bool
	}{
		{"running", false, false},
		{"booting", true, false},
		{"force", false, true},
		{"force while booting", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := host.Process{PID: 15, Created: 20}
			found := !tc.starting
			calls := 0
			fx := StopEffects{
				Find: func() (host.Process, bool, error) {
					if !found {
						found = true
						return host.Process{}, false, nil
					}
					return p, true, nil
				},
				Starting:       func() bool { return tc.starting },
				Booting:        func() bool { return tc.starting },
				PublishReceipt: func(host.Process) bool { return false },
				Ops: func(_ context.Context, q host.Process, _ *diag.ShutdownTrace) Ops {
					return Ops{
						VerifiedStop: func(force bool, until time.Time) (string, bool, error) {
							calls++
							if q != p || force != tc.force || time.Until(until) <= 0 {
								t.Fatal("lost target or budget")
							}
							return "", false, refused
						},
						ForceKill: func(time.Duration) error {
							t.Fatal("host kill bypassed verification")
							return nil
						},
					}
				},
			}
			_, err := Execute(t.Context(), logx.Nop(), StopRequest{Index: 1, Force: tc.force, StartWait: time.Second, Policy: DefaultPolicy()}, fx)
			if err != refused || calls != 1 {
				t.Fatalf("verified stop %d, err %v", calls, err)
			}
		})
	}
}
