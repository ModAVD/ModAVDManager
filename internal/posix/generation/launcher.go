//go:build (darwin && arm64 && cgo) || (linux && amd64)

package generation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"syscall"
	"time"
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

func (s *Store) resolve(ctx context.Context, st *State) (Selection, error) {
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
	err := s.change(ctx, func(st *State) (bool, error) {
		if st.Active == nil || st.Active.ID != id || *st.CommitID != commit {
			return false, ErrStale
		}
		if st.bad(id) {
			return false, nil
		}
		st.Bad = append(st.Bad, Fault{GenerationID: id, Source: "active", Reason: string(e)})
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
// selection can still describe a healthy fallback.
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
	if err := s.register(ctx, r, retry); err != nil {
		return Selection{}, err
	}
	result, err := s.advance(ctx)
	if err == nil && (result.Generation.ID != r.ID || result.Warning == "candidate_rejected") {
		return result, ErrRejected
	}
	return result, err
}

func (s *Store) register(ctx context.Context, r Ref, retry bool) error {
	if !r.valid() {
		return ErrInvalid
	}
	return s.change(ctx, func(st *State) (bool, error) {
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
		st.Pending = &Pending{OperationID: newID(), Kind: "upgrade", Candidate: r}
		st.Recovery = nil
		return true, nil
	})
}

func sameAttempt(a, b *Pending) bool {
	return a != nil && b != nil && a.OperationID == b.OperationID && a.Candidate.ID == b.Candidate.ID && a.Kind == b.Kind &&
		a.Attempts == b.Attempts && (a.AttemptID == nil && b.AttemptID == nil || a.AttemptID != nil && b.AttemptID != nil && *a.AttemptID == *b.AttemptID)
}
func exhausted(st *State) bool {
	return st.Pending.Attempts >= maxAttempts || (st.Pending.Kind == "rollback" && st.Recovery.Attempts >= maxRecovery)
}

func (s *Store) reserve(ctx context.Context, expected *Pending) (*Pending, error) {
	var reserved *Pending
	err := s.change(ctx, func(st *State) (bool, error) {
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

func (s *Store) reject(ctx context.Context, p *Pending, reason string) error {
	return s.change(ctx, func(st *State) (bool, error) {
		if !sameAttempt(st.Pending, p) {
			return false, ErrStale
		}
		// A retry of a known-good install may time out or be interrupted.
		// Reject that attempt without invalidating the live commit unless
		// verification or the trial supplied concrete fault evidence.
		sameActive := st.Active != nil && st.Active.ID == p.Candidate.ID
		if (!sameActive || Evidence(reason).valid()) && !st.bad(p.Candidate.ID) {
			st.Bad = append(st.Bad, Fault{GenerationID: p.Candidate.ID, Source: "trial", Reason: reason})
		}
		st.Pending = nil
		return true, nil
	})
}

// Retain only a distinct, still verifiable stable pair. A concurrent fault
// report is checked again under state.lock before updating the references.
func (s *Store) commit(ctx context.Context, p *Pending) (Selection, error) {
	before, err := s.state()
	if err != nil {
		return Selection{}, err
	}
	if p.AttemptID == nil || !sameAttempt(before.Pending, p) {
		return Selection{}, ErrStale
	}
	var verified []*Ref
	for _, old := range []*Ref{before.Active, before.PreviousStable} {
		if old != nil && old.ID != p.Candidate.ID && !before.bad(old.ID) && s.verify(ctx, *old) == nil {
			verified = append(verified, old)
		}
	}
	id := newID()
	err = s.change(ctx, func(st *State) (bool, error) {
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
		st.Bad = slices.DeleteFunc(st.Bad, func(f Fault) bool { return f.GenerationID == st.Active.ID })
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

// One reservation is spent even if the owner dies before exec. A new owner
// can only enter here after reacquiring trial.lock.
func (s *Store) runPending(ctx context.Context, st *State) (Selection, error) {
	p := st.Pending
	fail := func(reason string) (Selection, error) {
		if err := s.reject(ctx, p, reason); err != nil {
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
		return Selection{}, err
	}
	var err error
	p, err = s.reserve(ctx, p)
	if err != nil {
		return Selection{}, err
	}
	trialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	err = s.trial(trialCtx, p.Candidate, *p.AttemptID)
	if trialCtx.Err() != nil {
		err = trialCtx.Err()
	}
	cancel()
	if ctx.Err() != nil {
		return Selection{}, ctx.Err()
	}
	if err == nil {
		// A successful probe does not permit switching to a payload that
		// changed while the child was running.
		if check := s.verify(ctx, p.Candidate); check != nil {
			var evidence Evidence
			if errors.As(check, &evidence) && evidence.valid() {
				return fail(string(evidence))
			}
			return Selection{}, check
		}
		return s.commit(ctx, p)
	}
	reason := "trial_failed"
	var evidence Evidence
	switch {
	case errors.As(err, &evidence) && evidence.valid():
		return fail(string(evidence))
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EROFS), errors.Is(err, syscall.EDQUOT), errors.Is(err, syscall.ENOMEM):
		return Selection{}, err
	case errors.Is(err, context.DeadlineExceeded):
		reason = "trial_timeout"
	case errors.Is(err, syscall.EAGAIN), errors.Is(err, syscall.EINTR):
		reason = "temporary_io"
	default:
		return fail(reason)
	}
	if p.Attempts >= maxAttempts || (p.Kind == "rollback" && st.Recovery.Attempts+1 >= maxRecovery) {
		return fail(reason)
	}
	next, err := s.state()
	if err != nil {
		return Selection{}, err
	}
	if !sameAttempt(next.Pending, p) {
		return Selection{}, ErrStale
	}
	return s.runPending(ctx, next)
}

// Recover is allowed only for an interactive bootstrap or explicit recovery.
// The common healthy cold path works even on a read-only installation.
func (s *Store) Recover(ctx context.Context) (Selection, error) {
	st, err := s.state()
	if err == nil && st.Pending == nil && st.Active != nil && !st.bad(st.Active.ID) {
		result, check := s.resolve(ctx, st)
		var e Evidence
		if check == nil || !errors.As(check, &e) {
			return result, check
		}
	}
	if errors.Is(err, ErrUpgrade) {
		return Selection{}, err
	}
	lock, err := s.lock(ctx, trialLock)
	if err != nil {
		return Selection{}, err
	}
	defer lock.Close()
	return s.advance(ctx)
}

// advance requires trial.lock. A failed upgrade may leave a healthy default;
// only a confirmed active fault allows moving on to a rollback.
func (s *Store) advance(ctx context.Context) (Selection, error) {
	var rejected error
	for {
		if err := ctx.Err(); err != nil {
			return Selection{}, err
		}
		st, err := s.state()
		if errors.Is(err, ErrInvalid) || errors.Is(err, os.ErrNotExist) {
			if err = s.rebuild(ctx); err != nil {
				return Selection{}, err
			}
			continue
		}
		if err != nil {
			return Selection{}, err
		}
		if _, err = s.checkpoint(); err != nil {
			return Selection{}, err
		}
		if st.Pending != nil {
			result, err := s.runPending(ctx, st)
			if !errors.Is(err, ErrRejected) {
				return result, err
			}
			rejected = err
			continue
		}
		if st.Active != nil && !st.bad(st.Active.ID) {
			result, check := s.resolve(ctx, st)
			if check == nil {
				if rejected != nil {
					result.Warning = "candidate_rejected"
				}
				return result, nil
			}
			var e Evidence
			if !errors.As(check, &e) || !e.valid() {
				return Selection{}, check
			}
			if err = s.RecordActiveFault(ctx, st.Active.ID, *st.CommitID, e); err != nil && !errors.Is(err, ErrStale) {
				return Selection{}, err
			}
			continue
		}
		if err = s.rollback(ctx, st); err != nil {
			return Selection{}, errors.Join(err, rejected)
		}
	}
}
