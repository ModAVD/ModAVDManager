package bridge

import (
	"context"
	"errors"
	"slices"
	"testing"

	"modavd/internal/host"
)

func TestConfirmPublishesOnlySameBootPayload(t *testing.T) {
	q := host.Process{PID: 15, Created: 64}
	for _, name := range []string{"match", "wrong-payload", "kept-prior", "commit-error"} {
		t.Run(name, func(t *testing.T) {
			var order []string
			commitErr := errors.New("cannot write checked receipt")
			fx := ConfirmationEffects{
				Boot: func(context.Context) (BootEvidence, error) {
					order = append(order, "boot")
					return BootEvidence{Launched: true, Process: q}, nil
				},
				Probe: func(ctx context.Context, observed host.Process) (string, error) {
					order = append(order, "probe")
					if observed.PID != q.PID || observed.Created != q.Created {
						t.Fatal(observed)
					}
					switch name {
					case "wrong-payload":
						return "different", nil
					case "kept-prior":
						return "prior", nil
					default:
						return "target", nil
					}
				},
				Commit: func(id string) error {
					order = append(order, id)
					if name == "commit-error" {
						return commitErr
					}
					return nil
				},
				DiscardBackup: func() { order = append(order, "discard") },
			}
			err := Confirm(t.Context(), 3, t.TempDir(), &Snapshot{Payload: "target", Previous: "prior"}, true, false, fx)
			want := []string{"boot", "probe", "target", "discard"}
			switch name {
			case "wrong-payload":
				want = want[:2]
				if err == nil {
					t.Fatal("unconfirmed payload accepted")
				}
			case "kept-prior":
				want[2] = "prior"
			case "commit-error":
				want = want[:3]
				if !errors.Is(err, commitErr) {
					t.Fatal(err)
				}
			}
			if !slices.Equal(order, want) {
				t.Errorf("order %v; want %v", order, want)
			}
		})
	}
}

func TestConfirmRestoredRejectsAdoptionWithoutMutatingRecovery(t *testing.T) {
	err := ConfirmRestored(t.Context(), 3, &Snapshot{Payload: "target", Previous: "prior"}, RestoreConfirmation{
		Boot: func(context.Context) (BootEvidence, error) { return BootEvidence{Launched: false}, nil },
	})
	if err == nil {
		t.Fatal("adoption counted as a restore boot")
	}
}
