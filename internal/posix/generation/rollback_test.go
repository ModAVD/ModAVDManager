//go:build darwin || linux

package generation

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
)

func brokenActive(t *testing.T) *Store {
	t.Helper()
	s := fixture(t)
	install(t, s, pair("a"))
	b := install(t, s, pair("b"))
	must(t, s.RecordActiveFault(t.Context(), b.Generation.ID, b.CommitID, Crash))
	return s
}

func TestRollbackCancellation(t *testing.T) {
	for _, tc := range []struct {
		stage string
		prior int
	}{{"registered", 0}, {"reserved", 0}, {"trial", 0}, {"retry", 1}, {"prior budget", 2}} {
		t.Run(tc.stage, func(t *testing.T) {
			s := brokenActive(t)
			if tc.stage == "prior budget" {
				must(t, s.change(t.Context(), func(st *state) (bool, error) {
					st.Recovery = &recoveryRound{RoundID: newID(), Attempts: tc.prior}
					return true, nil
				}))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.syncDir = func(dir *os.File) error {
				if err := syncDirectory(dir); err != nil {
					return err
				}
				p := readState(t, s).Pending
				if p != nil && (tc.stage == "registered" && p.Attempts == 0 || tc.stage == "reserved" && p.Attempts == 1) {
					cancel()
				}
				return nil
			}
			calls := 0
			s.trial = func(_ context.Context, r Ref, _ string) error {
				if r != pair("a") || tc.stage == "registered" || tc.stage == "reserved" {
					t.Fatal("unexpected trial", r)
				}
				calls++
				if tc.stage == "retry" && calls == 1 {
					return context.DeadlineExceeded
				}
				cancel()
				return context.Canceled
			}
			if _, err := s.Recover(ctx); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			st := readState(t, s)
			if st.Pending != nil || st.Recovery == nil || st.Recovery.Attempts != tc.prior || len(st.Bad) != 1 || !st.bad(pair("b").ID) {
				t.Fatal(st.Pending, st.Recovery, st.Bad)
			}
			s.syncDir = syncDirectory
			s.trial = func(context.Context, Ref, string) error { return nil }
			if got, err := s.Activate(t.Context(), pair("c"), false); err != nil || got.Generation != pair("c") {
				t.Fatal(got, err)
			}
		})
	}
}

func TestCancelInheritedRollback(t *testing.T) {
	for _, initial := range []string{"registered", "reserved"} {
		for _, stage := range []string{"verify", "reserve", "trial"} {
			t.Run(initial+"/"+stage, func(t *testing.T) {
				s := brokenActive(t)
				p, err := s.rollback(t.Context(), readState(t, s))
				must(t, err)
				if initial == "reserved" {
					p, err = s.reserve(t.Context(), p)
					must(t, err)
				}
				prior := *readState(t, s).Recovery
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				s.verify = func(context.Context, Ref) error {
					if stage == "verify" {
						cancel()
						return ctx.Err()
					}
					if stage == "reserve" {
						cancel()
					}
					return nil
				}
				s.trial = func(context.Context, Ref, string) error {
					if stage != "trial" {
						t.Fatal("unexpected trial")
					}
					cancel()
					return ctx.Err()
				}
				if _, err := s.Recover(ctx); !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				st := readState(t, s)
				if !sameAttempt(st.Pending, p) || st.Recovery == nil || *st.Recovery != prior || !st.bad(pair("b").ID) {
					t.Fatal(st.Pending, st.Recovery, st.Bad)
				}
			})
		}
	}
}

func TestRollbackWriteConflict(t *testing.T) {
	for _, stage := range []string{"registration", "reservation", "stale"} {
		t.Run(stage, func(t *testing.T) {
			s := brokenActive(t)
			var seen *pendingTrial
			want := ErrUnconfirmed
			if stage == "stale" {
				want = ErrStale
				// Another attempt wins between verification and reserve.
				s.verify = func(ctx context.Context, _ Ref) error {
					if p := readState(t, s).Pending; p != nil {
						var err error
						seen, err = s.reserve(ctx, p)
						must(t, err)
					}
					return nil
				}
			} else {
				s.syncDir = func(f *os.File) error {
					p := readState(t, s).Pending
					if p != nil && (stage == "registration" || p.Attempts == 1) {
						seen = p
						return syscall.EIO
					}
					return syncDirectory(f)
				}
			}
			s.trial = func(context.Context, Ref, string) error { t.Fatal("unexpected trial"); return nil }
			if _, err := s.Recover(t.Context()); !errors.Is(err, want) {
				t.Fatal(err)
			}
			st := readState(t, s)
			if !sameAttempt(st.Pending, seen) || st.Recovery.Attempts != seen.Attempts || !st.bad(pair("b").ID) {
				t.Fatal(st.Pending, st.Recovery, st.Bad)
			}
		})
	}
}

func TestCanceledRebuildRetainsCheckpointTrial(t *testing.T) {
	s := fixture(t)
	a := install(t, s, pair("a"))
	must(t, os.Remove(s.control(activeFile)))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.trial = func(context.Context, Ref, string) error { cancel(); return ctx.Err() }
	if _, err := s.Recover(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	st := readState(t, s)
	if st.Active != nil || st.Pending == nil || st.Pending.Candidate != a.Generation || st.Pending.Attempts != 0 || st.Recovery.Attempts != 0 {
		t.Fatal(st)
	}
	if _, err := s.Activate(t.Context(), pair("c"), false); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	s.trial = func(context.Context, Ref, string) error { return nil }
	if got, err := s.Recover(t.Context()); err != nil || got.Generation != a.Generation {
		t.Fatal(got, err)
	}
}

func TestRollbackCancellationCannotWithdrawNewerAttempt(t *testing.T) {
	s := brokenActive(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var newer *pendingTrial
	s.trial = func(context.Context, Ref, string) error {
		var err error
		newer, err = s.reserve(t.Context(), readState(t, s).Pending)
		must(t, err)
		cancel()
		return ctx.Err()
	}
	if _, err := s.Recover(ctx); !errors.Is(err, ErrStale) || !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	st := readState(t, s)
	if !sameAttempt(st.Pending, newer) || st.Recovery.Attempts != 2 || !st.bad(pair("b").ID) {
		t.Fatal(st)
	}
}

func TestRollbackPreservesIndeterminateAttempt(t *testing.T) {
	for _, cause := range []error{ErrBusy, ErrStale, ErrUnconfirmed, ErrInvalid, ErrBlocked, ErrUpgrade} {
		t.Run(cause.Error(), func(t *testing.T) {
			s := brokenActive(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var seen *pendingTrial
			s.trial = func(context.Context, Ref, string) error {
				seen = readState(t, s).Pending
				cancel()
				return cause
			}
			if _, err := s.Recover(ctx); !errors.Is(err, cause) {
				t.Fatal(err)
			}
			st := readState(t, s)
			if !sameAttempt(st.Pending, seen) || st.Recovery.Attempts != 1 || !st.bad(pair("b").ID) {
				t.Fatal(st)
			}
		})
	}
}
