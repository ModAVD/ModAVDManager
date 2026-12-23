//go:build darwin || linux

package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
)

// The checkpoint is an independent candidate, never a second active pointer.
func (s *Store) rollback(ctx context.Context, st *state) (*pendingTrial, error) {
	if st.Recovery != nil && st.Recovery.Attempts >= maxRecovery {
		return nil, ErrBlocked
	}
	cp, err := s.usableCheckpoint()
	if err != nil {
		return nil, err
	}
	choices := []*Ref{st.PreviousStable, st.LastKnownGood}
	if cp != nil {
		choices = append(choices, &cp.LastKnownGood)
	}
	seen := map[string]bool{}
	if st.Active != nil {
		seen[st.Active.ID] = true
	}
	for _, ref := range choices {
		if ref == nil || seen[ref.ID] || st.bad(ref.ID) {
			continue
		}
		seen[ref.ID] = true
		check := s.verify(ctx, *ref)
		var evidence Evidence
		writeCtx := ctx
		if check != nil {
			if !errors.As(check, &evidence) || !evidence.valid() {
				return nil, check
			}
			writeCtx = context.WithoutCancel(ctx)
		}
		var created *pendingTrial
		err = s.change(writeCtx, func(current *state) (bool, error) {
			if current.RecordID != st.RecordID || current.Pending != nil {
				return false, ErrStale
			}
			if current.Recovery == nil {
				current.Recovery = &recoveryRound{RoundID: newID()}
			}
			if check != nil {
				current.Bad = append(current.Bad, fault{GenerationID: ref.ID, Source: "trial", Reason: string(evidence)})
			} else {
				created = &pendingTrial{OperationID: newID(), Kind: "rollback", Candidate: *ref}
				current.Pending = created
			}
			return true, nil
		})
		if err != nil {
			return nil, err
		}
		// Re-read all references and the budget on the next iteration.
		return created, nil
	}
	return nil, ErrBlocked
}

// Preserve bad v1 bytes before replacing them. A document whose schema cannot
// be identified (including duplicate keys) must be repaired externally.
func (s *Store) rebuild(ctx context.Context) error {
	raw, err := readBounded(s.control(activeFile), maxRecord)
	missing := errors.Is(err, os.ErrNotExist)
	if !missing {
		if err != nil {
			return err
		}
		if err = schema(raw, ""); err != nil {
			return err
		}
		var decoded state
		if decodeRecord(raw, activeFile, &decoded) == nil {
			return ErrStale
		}
	}
	cp, err := s.checkpoint()
	if err != nil {
		return err
	}
	if cp == nil {
		return ErrBlocked
	}
	if err = s.verify(ctx, cp.LastKnownGood); err != nil {
		return err
	}
	lock, err := s.lock(ctx, stateLock)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = s.confirm(); err != nil {
		return err
	}
	now, err := s.checkpoint()
	if err != nil {
		return err
	}
	if now == nil || now.CommitID != cp.CommitID || now.LastKnownGood.ID != cp.LastKnownGood.ID {
		return ErrStale
	}
	current, err := readBounded(s.control(activeFile), maxRecord)
	if missing {
		if !errors.Is(err, os.ErrNotExist) {
			return ErrStale
		}
	} else {
		if err != nil || !bytes.Equal(current, raw) {
			return ErrStale
		}
		if err = s.replace(s.control("damaged-"+newID()+".json"), raw); err != nil {
			return err
		}
	}
	// This pending rollback is the only link to a recoverable selection
	// in the rebuilt state. Treat it as inherited, even in this call:
	// cancellation must leave it available for explicit recovery.
	st := state{Schema: 1, RecordID: newID(), Bad: []fault{}, Recovery: &recoveryRound{RoundID: newID()},
		Pending: &pendingTrial{OperationID: newID(), Kind: "rollback", Candidate: cp.LastKnownGood}}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.replace(s.control(activeFile), data)
}
