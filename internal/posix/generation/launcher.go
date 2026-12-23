//go:build darwin || linux

package generation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
)

// Evidence describes a confirmed program failure before workspace access.
// A timeout, permissions failure, user cancellation or workspace protocol
// mismatch is never admissible evidence.
type Evidence string

const (
	Signature  Evidence = "invalid_signature"
	Payload    Evidence = "invalid_payload"
	Executable Evidence = "exec_failed"
	Loader     Evidence = "dyld_failed"
	Crash      Evidence = "pre_handshake_crash"
	Protocol   Evidence = "incompatible_protocol"
)

func (e Evidence) Error() string { return string(e) }
func (e Evidence) valid() bool {
	switch e {
	case Signature, Payload, Executable, Loader, Crash, Protocol:
		return true
	}
	return false
}

type Selection struct {
	Generation Ref    `json:"generation"`
	CommitID   string `json:"active_commit_id"`
	Warning    string `json:"warning,omitempty"`
}

// ResolveDefault is deliberately independent of checkpoint, locks and
// recovery. It neither starts a process nor changes the selected pair.
func (s *Store) ResolveDefault(ctx context.Context) (Selection, error) {
	st, err := s.state()
	if err != nil {
		return Selection{}, fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	return s.resolve(ctx, st)
}

func (s *Store) resolve(ctx context.Context, st *state) (Selection, error) {
	if st.Active == nil || st.bad(st.Active.ID) {
		return Selection{}, ErrBlocked
	}
	if err := s.verify(ctx, *st.Active); err != nil {
		return Selection{}, fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	return Selection{Generation: *st.Active, CommitID: *st.CommitID}, nil
}

// RecordActiveFault returns ErrStale to make callers resolve the new commit.
// It never chooses another generation on behalf of an ordinary workspace.
func (s *Store) RecordActiveFault(ctx context.Context, id, commit string, e Evidence) error {
	if !e.valid() || !digest.MatchString(id) || !uuid.MatchString(commit) {
		return ErrInvalid
	}
	err := s.change(ctx, func(st *state) (bool, error) {
		if st.Active == nil || st.Active.ID != id || *st.CommitID != commit {
			return false, ErrStale
		}
		if st.bad(id) {
			return false, nil
		}
		st.Bad = append(st.Bad, fault{GenerationID: id, Source: "active", Reason: string(e)})
		return true, nil
	})
	if err != nil && !errors.Is(err, ErrStale) {
		return fmt.Errorf("%w: %w", ErrFaultWrite, err)
	}
	return err
}

// Activate selects a published Manager/Core pair. Its files must remain
// available throughout verification and the trial. Only an explicit retry
// may try a previously rejected pair again. On rejection the returned
// selection can still describe a healthy fallback. A local error ends a
// new upgrade without rejecting the pair. Call Activate again to retry it
// with a fresh budget or to select a different pair. Cancellation or expiry
// of the caller's deadline during a resumed trial preserves the previous
// owner's registration and spent attempts.
func (s *Store) Activate(ctx context.Context, r Ref, retry bool) (Selection, error) {
	if !r.valid() {
		return Selection{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Selection{}, err
	}
	if err := s.initialize(); err != nil {
		return Selection{}, err
	}
	lock, err := s.lock(ctx, trialLock)
	if err != nil {
		return Selection{}, err
	}
	defer lock.Close()
	created, err := s.register(ctx, r, retry)
	if err != nil {
		return Selection{}, err
	}
	result, err := s.advance(ctx, created)
	if err == nil && (result.Generation.ID != r.ID || result.Warning == "candidate_rejected") {
		return result, ErrRejected
	}
	return result, err
}

// A resumed trial belongs to an earlier operation. Only the caller that
// created a registration may withdraw it before the first reservation.
func (s *Store) register(ctx context.Context, r Ref, retry bool) (*pendingTrial, error) {
	if !r.valid() {
		return nil, ErrInvalid
	}
	var created *pendingTrial
	err := s.change(ctx, func(st *state) (bool, error) {
		if p := st.Pending; p != nil {
			if p.Candidate.ID != r.ID {
				return false, ErrBusy
			}
			return false, nil
		}
		if st.bad(r.ID) && !retry {
			return false, ErrRejected
		}
		if st.Active != nil && st.Active.ID == r.ID && !retry {
			return false, nil
		}
		created = &pendingTrial{OperationID: newID(), Kind: "upgrade", Candidate: r}
		st.Pending = created
		st.Recovery = nil
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

func sameAttempt(a, b *pendingTrial) bool {
	return a != nil && b != nil && a.OperationID == b.OperationID && a.Candidate.ID == b.Candidate.ID && a.Kind == b.Kind &&
		a.Attempts == b.Attempts && (a.AttemptID == nil && b.AttemptID == nil || a.AttemptID != nil && b.AttemptID != nil && *a.AttemptID == *b.AttemptID)
}
func exhausted(st *state) bool {
	return st.Pending.Attempts >= maxAttempts || (st.Pending.Kind == "rollback" && st.Recovery.Attempts >= maxRecovery)
}

func (s *Store) reserve(ctx context.Context, expected *pendingTrial) (*pendingTrial, error) {
	var reserved *pendingTrial
	err := s.change(ctx, func(st *state) (bool, error) {
		p := st.Pending
		if !sameAttempt(p, expected) || exhausted(st) {
			return false, ErrStale
		}
		p.AttemptID = new(newID())
		p.Attempts++
		if p.Kind == "rollback" {
			st.Recovery.Attempts++
		}
		reserved = p
		return true, nil
	})
	return reserved, err
}

func (s *Store) reject(ctx context.Context, p *pendingTrial, reason string) error {
	return s.change(ctx, func(st *state) (bool, error) {
		if !sameAttempt(st.Pending, p) {
			return false, ErrStale
		}
		// A retry of a known-good install may time out or be interrupted.
		// Reject that attempt without invalidating the live commit unless
		// verification or the trial supplied concrete fault evidence.
		sameActive := st.Active != nil && st.Active.ID == p.Candidate.ID
		if (!sameActive || Evidence(reason).valid()) && !st.bad(p.Candidate.ID) {
			st.Bad = append(st.Bad, fault{GenerationID: p.Candidate.ID, Source: "trial", Reason: reason})
		}
		st.Pending = nil
		return true, nil
	})
}

// Retain only a distinct, still verifiable stable pair. A concurrent fault
// report is checked again under state.lock before updating the references.
func (s *Store) commit(ctx context.Context, p *pendingTrial) (Selection, error) {
	before, err := s.state()
	if err != nil {
		return Selection{}, err
	}
	if p.AttemptID == nil || !sameAttempt(before.Pending, p) {
		return Selection{}, ErrStale
	}
	var verified []*Ref
	for _, old := range []*Ref{before.Active, before.PreviousStable} {
		if old == nil || old.ID == p.Candidate.ID || before.bad(old.ID) {
			continue
		}
		if err := s.verify(ctx, *old); err != nil {
			var evidence Evidence
			if errors.As(err, &evidence) && evidence.valid() {
				continue
			}
			return Selection{}, err
		}
		verified = append(verified, old)
	}
	id := newID()
	err = s.change(ctx, func(st *state) (bool, error) {
		if !sameAttempt(st.Pending, p) {
			return false, ErrStale
		}
		st.PreviousStable = nil
		for _, old := range verified {
			if !st.bad(old.ID) {
				st.PreviousStable = old
				break
			}
		}
		st.Active = &st.Pending.Candidate
		st.LastKnownGood = st.Active
		st.CommitID = &id
		st.Pending = nil
		st.Recovery = nil
		st.Bad = slices.DeleteFunc(st.Bad, func(f fault) bool { return f.GenerationID == st.Active.ID })
		return true, nil
	})
	if err != nil {
		return Selection{}, err
	}
	result := Selection{Generation: p.Candidate, CommitID: id}
	if err = s.refresh(ctx, id); err != nil {
		result.Warning = "checkpoint_not_refreshed"
	}
	return result, nil
}

// A failed state write may have taken effect, or the lock or record may
// be unavailable. Retrying the same change cannot safely release a trial.
func canAbandon(err error) bool {
	return !errors.Is(err, ErrUnconfirmed) && !errors.Is(err, ErrStale) && !errors.Is(err, ErrBusy) &&
		!errors.Is(err, ErrUpgrade) && !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrBlocked)
}

// Stop an operation after a local failure, even if the caller was canceled.
// Release only this owner's reservation. Interrupted owners still leave a
// durable attempt for recovery, and earlier rollback attempts stay charged.
func (s *Store) abandon(ctx context.Context, p, restore *pendingTrial, reserved bool, cause error) error {
	if !canAbandon(cause) {
		return cause
	}
	// Ordinary local upgrade failures still allow choosing a different
	// pair. Cancellation and inherited rollbacks retain the prior record.
	canceled := ctx.Err() != nil || errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded)
	if p.Kind == "upgrade" && !canceled {
		restore = nil
	}
	if !reserved && restore != nil {
		return cause
	}
	err := s.change(context.WithoutCancel(ctx), func(st *state) (bool, error) {
		if !sameAttempt(st.Pending, p) {
			return false, ErrStale
		}
		st.Pending = restore
		if reserved && p.Kind == "rollback" {
			st.Recovery.Attempts--
		}
		return true, nil
	})
	return errors.Join(cause, err)
}

// One reservation is spent even if the owner dies before exec. A new owner
// can only enter here after reacquiring trial.lock.
func (s *Store) runPending(ctx context.Context, st *state, owned bool) (Selection, error) {
	p := st.Pending
	// reserve reads a fresh state, so this snapshot still describes the
	// previous owner's exact attempt if we have to undo our reservation.
	var restore *pendingTrial
	if !owned {
		restore = p
	}
	fail := func(reason string) (Selection, error) {
		// A confirmed crash or invalid payload remains evidence even if
		// the caller canceled while the result was in flight.
		writeCtx := ctx
		if Evidence(reason).valid() {
			writeCtx = context.WithoutCancel(ctx)
		}
		if err := s.reject(writeCtx, p, reason); err != nil {
			return Selection{}, err
		}
		return Selection{}, fmt.Errorf("%w: %s", ErrRejected, reason)
	}
	if exhausted(st) {
		return fail("attempts_exhausted")
	}
	if err := s.verify(ctx, p.Candidate); err != nil {
		var e Evidence
		if errors.As(err, &e) && e.valid() {
			return fail(string(e))
		}
		return Selection{}, s.abandon(ctx, p, restore, false, err)
	}
	reserved, err := s.reserve(ctx, p)
	if err != nil {
		return Selection{}, s.abandon(ctx, p, restore, false, err)
	}
	p = reserved
	local := func(cause error) (Selection, error) {
		return Selection{}, s.abandon(ctx, p, restore, true, cause)
	}
	// Cancellation may have arrived while the reservation was syncing.
	if err := ctx.Err(); err != nil {
		return local(err)
	}
	trialCtx, cancel := context.WithTimeout(ctx, s.trialTimeout)
	err = s.trial(trialCtx, p.Candidate, *p.AttemptID)
	expired := trialCtx.Err()
	cancel()
	var evidence Evidence
	if errors.As(err, &evidence) && evidence.valid() {
		return fail(string(evidence))
	}
	if !canAbandon(err) {
		return Selection{}, err
	}
	if ctx.Err() != nil {
		return local(ctx.Err())
	}
	if err == nil {
		err = expired
	}
	if err == nil {
		// A successful probe does not permit switching to a payload that
		// changed while the child was running.
		if check := s.verify(ctx, p.Candidate); check != nil {
			if errors.As(check, &evidence) && evidence.valid() {
				return fail(string(evidence))
			}
			return local(check)
		}
		result, err := s.commit(ctx, p)
		if err != nil {
			return local(err)
		}
		return result, err
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		return local(err)
	}
	if p.Attempts >= maxAttempts || (p.Kind == "rollback" && st.Recovery.Attempts+1 >= maxRecovery) {
		return fail("trial_timeout")
	}
	next, err := s.state()
	if err != nil {
		return Selection{}, err
	}
	if !sameAttempt(next.Pending, p) {
		return Selection{}, ErrStale
	}
	return s.runPending(ctx, next, owned)
}

// checkActive is for explicit recovery only. Persist a verified fault
// against the exact commit even when cancellation races verification.
// A concurrent commit or a recorded fault requires a fresh state read.
func (s *Store) checkActive(ctx context.Context, st *state) (result Selection, reread bool, err error) {
	result, check := s.resolve(ctx, st)
	var e Evidence
	if !errors.As(check, &e) || !e.valid() {
		return result, false, check
	}
	err = s.RecordActiveFault(context.WithoutCancel(ctx), st.Active.ID, *st.CommitID, e)
	if err != nil && !errors.Is(err, ErrStale) {
		return Selection{}, false, err
	}
	return Selection{}, true, nil
}

// Recover is allowed only for an interactive bootstrap or explicit recovery.
// The common healthy cold path works even on a read-only installation.
func (s *Store) Recover(ctx context.Context) (Selection, error) {
	st, err := s.state()
	if err == nil && st.Pending == nil && st.Active != nil && !st.bad(st.Active.ID) {
		if result, reread, check := s.checkActive(ctx, st); !reread {
			return result, check
		}
	}
	if errors.Is(err, ErrUpgrade) {
		return Selection{}, err
	}
	if err := ctx.Err(); err != nil {
		return Selection{}, err
	}
	lock, err := s.lock(ctx, trialLock)
	if err != nil {
		return Selection{}, err
	}
	defer lock.Close()
	return s.advance(ctx, nil)
}

// Validate pending trials before handing them to runPending. Rebuilt
// records must pass the same checks as ordinary reads.
func (s *Store) nextState(ctx context.Context) (*state, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		st, err := s.state()
		if errors.Is(err, ErrInvalid) || errors.Is(err, os.ErrNotExist) {
			if err = s.rebuild(ctx); err != nil {
				return nil, err
			}
			continue
		}
		if err == nil && st.Pending != nil {
			_, err = s.usableCheckpoint()
		}
		return st, err
	}
}

// advance requires trial.lock. A failed upgrade may leave a healthy default;
// only a confirmed active fault allows moving on to a rollback.
func (s *Store) advance(ctx context.Context, created *pendingTrial) (Selection, error) {
	var rejected error
	for {
		st, err := s.nextState(ctx)
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			if created != nil {
				err = s.abandon(ctx, created, nil, false, err)
			}
			return Selection{}, err
		}
		if created != nil && !sameAttempt(st.Pending, created) {
			return Selection{}, ErrStale
		}
		if st.Pending != nil {
			result, err := s.runPending(ctx, st, created != nil)
			created = nil
			if !errors.Is(err, ErrRejected) {
				return result, err
			}
			rejected = err
			continue
		}
		if st.Active != nil && !st.bad(st.Active.ID) {
			result, reread, err := s.checkActive(ctx, st)
			if err != nil {
				return Selection{}, err
			}
			if reread {
				continue
			}
			cp, err := s.usableCheckpoint()
			if err != nil {
				return Selection{}, err
			}
			if rejected != nil {
				result.Warning = "candidate_rejected"
			} else if cp == nil || cp.CommitID != result.CommitID || cp.LastKnownGood != result.Generation {
				// Explicit activation can repair a lagging checkpoint. The
				// read-only ResolveDefault and healthy Recover paths never do.
				if err := s.refresh(ctx, result.CommitID); err != nil {
					result.Warning = "checkpoint_not_refreshed"
				}
			}
			return result, nil
		}
		if created, err = s.rollback(ctx, st); err != nil {
			return Selection{}, errors.Join(err, rejected)
		}
	}
}
