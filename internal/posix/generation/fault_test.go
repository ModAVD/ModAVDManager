//go:build darwin || linux

package generation

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRebuildUsesTheSameStrictV1Decoder(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"extra", `"bad":[]`, `"bad":[],"extra":true`},
		{"missing nullable", `"previous_stable":null,`, ""},
		{"case", `"active_commit_id"`, `"ACTIVE_COMMIT_ID"`},
		{"nested", `"manager_id":`, `"unknown":"v","manager_id":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			a := install(t, s, pair("a"))
			path := s.control(activeFile)
			raw := strings.Replace(string(contents(t, path)), tc.from, tc.to, 1)
			must(t, os.WriteFile(path, []byte(raw), 0600))
			if _, err := s.state(); !errors.Is(err, ErrInvalid) {
				t.Fatal("fixture not rejected", err)
			}
			got, err := s.Recover(t.Context())
			if err != nil || got.Generation != a.Generation || got.CommitID == a.CommitID {
				t.Fatal("recovery", got, err)
			}
			backups, err := filepath.Glob(s.control("damaged-*.json"))
			must(t, err)
			if len(backups) != 1 || string(contents(t, backups[0])) != raw {
				t.Fatal("did not preserve damaged v1 bytes")
			}
		})
	}
}

func TestRebuildRejectsAmbiguousOrNewerVersion(t *testing.T) {
	for _, raw := range []string{`{"schema_version":1,"schema_version":1}`, `{"schema_version":2}`, "{}", "{"} {
		s := fixture(t)
		install(t, s, pair("a"))
		path := s.control(activeFile)
		must(t, os.WriteFile(path, []byte(raw), 0600))
		if _, err := s.Recover(t.Context()); err == nil || string(contents(t, path)) != raw {
			t.Fatal(raw, err)
		}
	}
}

func TestCheckpointUpgradeDuringActivationIsReported(t *testing.T) {
	s := fixture(t)
	a := install(t, s, pair("a"))
	path := s.control(checkpointFile)
	const newer = `{"schema_version":2}`
	s.verify = func(context.Context, Ref) error {
		return os.WriteFile(path, []byte(newer), 0600)
	}
	if _, err := s.Activate(t.Context(), a.Generation, false); !errors.Is(err, ErrUpgrade) {
		t.Fatalf("concurrent checkpoint was ignored: %v", err)
	}
	if string(contents(t, path)) != newer {
		t.Fatal("future checkpoint lost")
	}
}

func TestLocalRollbackErrorReleasesOnlyCurrentAttempt(t *testing.T) {
	s := fixture(t)
	a := install(t, s, pair("a"))
	b := install(t, s, pair("b"))
	must(t, s.RecordActiveFault(t.Context(), b.Generation.ID, b.CommitID, Crash))
	s.trial = func(context.Context, Ref, string) error { return os.ErrPermission }
	if _, err := s.Recover(t.Context()); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	st := readState(t, s)
	if st.Pending != nil || st.bad(a.Generation.ID) || !st.bad(b.Generation.ID) ||
		st.Recovery == nil || st.Recovery.Attempts != 0 {
		t.Fatal(st)
	}
	s.trial = func(context.Context, Ref, string) error { return nil }
	c := pair("c")
	if got, err := s.Activate(t.Context(), c, false); err != nil || got.Generation != c {
		t.Fatal(got, err)
	}
}

func TestLocalFailureReleasesPending(t *testing.T) {
	for _, stage := range []string{"verify", "trial", "commit"} {
		t.Run(stage, func(t *testing.T) {
			s := fixture(t)
			a := install(t, s, pair("a"))
			b, c := pair("b"), pair("c")
			failed := false
			s.verify = func(_ context.Context, r Ref) error {
				if stage == "verify" && r == b || stage == "commit" && r == a.Generation && !failed {
					failed = true
					return syscall.EIO
				}
				return nil
			}
			s.trial = func(_ context.Context, r Ref, _ string) error {
				if stage == "trial" && r == b {
					return syscall.EIO
				}
				return nil
			}
			if _, err := s.Activate(t.Context(), b, false); !errors.Is(err, syscall.EIO) {
				t.Fatal(err)
			}
			st := readState(t, s)
			if st.Pending != nil || st.bad(b.ID) || *st.CommitID != a.CommitID {
				t.Fatal("local failure left a stuck trial", st)
			}
			got, err := s.Recover(t.Context())
			if err != nil || got.CommitID != a.CommitID {
				t.Fatal("restarted failed trial", got, err)
			}
			if got, err = s.Activate(t.Context(), c, false); err != nil || got.Generation != c {
				t.Fatal("new candidate blocked", got, err)
			}
		})
	}
}

func TestCancelAfterRegistrationReleasesNewCandidate(t *testing.T) {
	for attempts, stage := range []string{"registered", "reserved"} {
		t.Run(stage, func(t *testing.T) {
			s := fixture(t)
			a := install(t, s, pair("a"))
			b, c := pair("b"), pair("c")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.syncDir = func(dir *os.File) error {
				if err := syncDirectory(dir); err != nil {
					return err
				}
				// Cancel as soon as the selected write is durable.
				if p := readState(t, s).Pending; p != nil && p.Candidate == b && p.Attempts == attempts {
					s.syncDir = syncDirectory
					cancel()
				}
				return nil
			}
			s.trial = func(_ context.Context, r Ref, _ string) error {
				if r == b {
					t.Fatal("started a canceled candidate")
				}
				return nil
			}
			if _, err := s.Activate(ctx, b, false); !errors.Is(err, context.Canceled) {
				t.Fatal("expected cancellation before launch", err)
			}
			st := readState(t, s)
			if st.Pending != nil || st.bad(b.ID) || *st.CommitID != a.CommitID {
				t.Fatal("canceled registration changed the default or left a pending trial", st)
			}
			if got, err := s.Recover(t.Context()); err != nil || got != a {
				t.Fatal("recovered a canceled candidate", got, err)
			}
			if got, err := s.Activate(t.Context(), c, false); err != nil || got.Generation != c {
				t.Fatal("new candidate blocked", got, err)
			}
		})
	}
}

func TestCancelResumedRegistrationPreservesPriorAttempt(t *testing.T) {
	s := fixture(t)
	b := pair("b")
	mustRegister(t, s, b, false)
	first, err := s.reserve(t.Context(), readState(t, s).Pending)
	must(t, err)
	created, err := s.register(t.Context(), b, false)
	must(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.advance(ctx, created); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !sameAttempt(first, readState(t, s).Pending) {
		t.Fatal("cancellation withdrew another owner's reservation")
	}
}

func TestCommitBusyKeepsReservation(t *testing.T) {
	s := fixture(t)
	b := pair("b")
	s.trial = func(context.Context, Ref, string) error {
		lock, err := s.lock(t.Context(), stateLock)
		must(t, err)
		t.Cleanup(func() { lock.Close() })
		return nil
	}
	if _, err := s.Activate(t.Context(), b, false); err != ErrBusy {
		t.Fatalf("expected a single busy result, got %v", err)
	}
	if p := readState(t, s).Pending; p == nil || p.Candidate != b || p.Attempts != 1 {
		t.Fatal("lost reservation", p)
	}
}

func TestVerifiedRecoveryFaultSurvivesCancellation(t *testing.T) {
	for _, phase := range []string{"active", "advance", "rollback"} {
		t.Run(phase, func(t *testing.T) {
			s := fixture(t)
			a := install(t, s, pair("a"))
			if phase == "rollback" {
				b := install(t, s, pair("b"))
				must(t, s.RecordActiveFault(t.Context(), b.Generation.ID, b.CommitID, Crash))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.verify = func(_ context.Context, r Ref) error {
				if r != a.Generation {
					t.Fatal("unexpected pair", r)
				}
				cancel()
				return Payload
			}
			var err error
			if phase == "advance" {
				_, err = s.Activate(ctx, a.Generation, false)
			} else {
				_, err = s.Recover(ctx)
			}
			st := readState(t, s)
			if !errors.Is(err, context.Canceled) || !st.bad(a.Generation.ID) || st.Pending != nil {
				t.Fatalf("confirmed fault lost or new trial started: %v %+v", err, st)
			}
		})
	}
}

func TestReserveBusyLeavesUnchangedAttempt(t *testing.T) {
	s := fixture(t)
	mustRegister(t, s, pair("a"), false)
	before := readState(t, s)
	lock, err := s.lock(t.Context(), stateLock)
	must(t, err)
	defer lock.Close()
	if _, err := s.runPending(t.Context(), before, false); err != ErrBusy {
		t.Fatalf("expected a single busy result, got %v", err)
	}
	if !sameAttempt(before.Pending, readState(t, s).Pending) {
		t.Fatal("changed a pending trial without a reservation")
	}
}

func TestPrivateControlRejectsWritablePeers(t *testing.T) {
	s := fixture(t)
	for _, mode := range []os.FileMode{0620, 0602} {
		must(t, os.Chmod(s.control(stateLock), mode))
		if f, err := openPrivate(s.control(stateLock), os.O_RDWR); err == nil {
			f.Close()
			t.Fatalf("accepted writable mode %o", mode)
		}
	}
}

func TestCancelledParentDoesNotEraseConfirmedFault(t *testing.T) {
	s := fixture(t)
	a := install(t, s, pair("a"))
	b := pair("b")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.trial = func(context.Context, Ref, string) error {
		cancel()
		return errors.Join(context.Canceled, Crash)
	}
	if _, err := s.Activate(ctx, b, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	st := readState(t, s)
	if st.Pending != nil || !st.bad(b.ID) || *st.CommitID != a.CommitID {
		t.Fatal(st)
	}
}

func TestDamagedCheckpointDoesNotBlockHealthyFallback(t *testing.T) {
	for _, damaged := range []string{"{", "{}", "not JSON", `{"schema_version":1,"last_known_good":null}`} {
		s := fixture(t)
		a := install(t, s, pair("a"))
		b := install(t, s, pair("b"))
		must(t, os.WriteFile(s.control(checkpointFile), []byte(damaged), 0600))
		must(t, s.RecordActiveFault(t.Context(), b.Generation.ID, b.CommitID, Crash))
		got, err := s.Recover(t.Context())
		must(t, err)
		if got.Generation.ID != a.Generation.ID || got.CommitID == a.CommitID {
			t.Fatal(got)
		}
		cp, err := s.checkpoint()
		if err != nil || cp == nil || cp.CommitID != got.CommitID {
			t.Fatal(cp, err)
		}
	}
}

func TestPruneOnlyPrivateControlRecords(t *testing.T) {
	s := fixture(t)
	pending := s.control(".pending-" + newID())
	alias := s.control(".pending-" + newID())
	other := s.control(".pending-note")
	must(t, os.WriteFile(pending, nil, 0600))
	must(t, os.WriteFile(other, nil, 0600))
	must(t, os.Symlink(other, alias))
	for range 5 {
		must(t, os.WriteFile(s.control("damaged-"+newID()+".json"), nil, 0600))
	}
	install(t, s, pair("a"))
	if _, err := os.Lstat(pending); !os.IsNotExist(err) {
		t.Fatal("stale temp", err)
	}
	for _, f := range []string{alias, other, s.control(stateLock), s.control(trialLock)} {
		_, err := os.Lstat(f)
		must(t, err)
	}
	backup, err := filepath.Glob(s.control("damaged-*.json"))
	must(t, err)
	if len(backup) != 3 {
		t.Fatal(backup)
	}
}

func TestFutureCheckpointRemainsUntouched(t *testing.T) {
	s := fixture(t)
	a := install(t, s, pair("a"))
	path := s.control(checkpointFile)
	future := `{"schema_version":2,"futureFeature":null}`
	must(t, os.WriteFile(path, []byte(future), 0600))
	if _, err := s.Activate(t.Context(), pair("b"), false); !errors.Is(err, ErrUpgrade) {
		t.Fatal(err)
	}
	if string(contents(t, path)) != future || *readState(t, s).CommitID != a.CommitID {
		t.Fatal("changed newer store")
	}
}

func TestTrialEvidenceWinsAtDeadline(t *testing.T) {
	s := fixture(t)
	s.trialTimeout = time.Millisecond
	a := install(t, s, pair("a"))
	s.trial = func(ctx context.Context, _ Ref, _ string) error { <-ctx.Done(); return errors.Join(ctx.Err(), Crash) }
	_, err := s.Activate(t.Context(), a.Generation, true)
	if err == nil {
		t.Fatal("retry accepted")
	}
	st := readState(t, s)
	if len(st.Bad) != 1 || st.Bad[0].Reason != string(Crash) {
		t.Fatal(st.Bad, err)
	}
}

func TestActivationRetriesOnlyLaggingCheckpoint(t *testing.T) {
	s := fixture(t)
	a := install(t, s, pair("a"))
	must(t, os.Remove(s.control(checkpointFile)))
	_, err := s.Recover(t.Context())
	must(t, err)
	if _, err := os.Stat(s.control(checkpointFile)); !os.IsNotExist(err) {
		t.Fatal("healthy recovery wrote a checkpoint", err)
	}
	got, err := s.Activate(t.Context(), a.Generation, false)
	must(t, err)
	cp, err := s.checkpoint()
	if err != nil || cp == nil || cp.CommitID != a.CommitID || got.CommitID != a.CommitID || got.Warning != "" {
		t.Fatal(cp, err, got)
	}
}

func TestNoInstallOverIndeterminateStore(t *testing.T) {
	s := fixture(t)
	install(t, s, pair("a"))
	must(t, os.WriteFile(s.control(checkpointFile), []byte("{"), 0600))
	must(t, os.Remove(s.control(activeFile)))
	if _, err := s.Activate(t.Context(), pair("b"), false); err == nil {
		t.Fatal("discarded the only recovery record")
	}
	if _, err := os.Lstat(s.control(activeFile)); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestLocalTrialErrorIsNotEvidence(t *testing.T) {
	for _, cause := range []error{context.Canceled, syscall.EIO, syscall.EINTR, syscall.EAGAIN, os.ErrPermission, errors.New("local failure")} {
		s := fixture(t)
		a := install(t, s, pair("a"))
		b := pair("b")
		s.trial = func(context.Context, Ref, string) error { return cause }
		for i := 0; i < maxAttempts+1; i++ {
			if _, err := s.Activate(t.Context(), b, false); !errors.Is(err, cause) {
				t.Fatal(cause, err)
			}
			st := readState(t, s)
			if st.bad(b.ID) || *st.CommitID != a.CommitID {
				t.Fatal(cause, st)
			}
		}
		s.trial = func(context.Context, Ref, string) error { return nil }
		got, err := s.Activate(t.Context(), b, false)
		if err != nil || got.Generation.ID != b.ID {
			t.Fatal(got, err)
		}
	}
}

func TestTransientVerificationKeepsStablePair(t *testing.T) {
	s := fixture(t)
	a := install(t, s, pair("a"))
	b := install(t, s, pair("b"))
	c := pair("c")
	s.verify = func(_ context.Context, r Ref) error {
		if r.ID == a.Generation.ID {
			return syscall.EIO
		}
		return nil
	}
	for i := 0; i < maxAttempts+1; i++ {
		if _, err := s.Activate(t.Context(), c, false); !errors.Is(err, syscall.EIO) {
			t.Fatal(err)
		}
		st := readState(t, s)
		if *st.CommitID != b.CommitID || st.PreviousStable == nil || st.PreviousStable.ID != a.Generation.ID || st.bad(c.ID) {
			t.Fatal(st)
		}
	}
}

func TestConcurrentTrialAndFault(t *testing.T) {
	s := fixture(t)
	a := install(t, s, pair("a"))
	b := install(t, s, pair("b"))
	started, release := make(chan struct{}), make(chan struct{})
	s.trial = func(ctx context.Context, _ Ref, _ string) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.Activate(ctx, pair("c"), false); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	must(t, s.RecordActiveFault(ctx, b.Generation.ID, b.CommitID, Crash))
	close(release)
	must(t, <-done)
	st := readState(t, s)
	if !st.bad(b.Generation.ID) || st.PreviousStable == nil || st.PreviousStable.ID != a.Generation.ID {
		t.Fatal(st)
	}
}

// A second process cannot enter a live trial. Closing the owning descriptor
// must make the very same installation usable by a new process.
func TestTrialAcrossProcesses(t *testing.T) {
	const env = "MODAVD_TEST_TRIAL_STORE"
	if base := os.Getenv(env); base != "" {
		s, err := OpenStore(base, func(context.Context, Ref) error { return nil }, func(context.Context, Ref, string) error { return nil }, fixtureVolume)
		must(t, err)
		s.lockWait = 75 * time.Millisecond
		_, err = s.Activate(t.Context(), pair("child"), false)
		if os.Getenv("MODAVD_TEST_TRIAL_HELD") == "yes" {
			if !errors.Is(err, ErrBusy) {
				t.Fatalf("child trial: %v", err)
			}
		} else {
			must(t, err)
		}
		return
	}
	s := fixture(t)
	run := func(held string) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTrialAcrossProcesses$")
		cmd.Env = append(os.Environ(), env+"="+s.base, "MODAVD_TEST_TRIAL_HELD="+held)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %s: %v", held, b, err)
		}
	}
	lock, err := s.lock(t.Context(), trialLock)
	must(t, err)
	run("yes")
	must(t, lock.Close())
	run("no")
	if got := readState(t, s); got.Active == nil || got.Active.ID != pair("child").ID {
		t.Fatal(got)
	}
}

func TestRejectedVolumeLeavesNoInstallation(t *testing.T) {
	base := filepath.Join(t.TempDir(), "planned", "install")
	s, err := OpenStore(base, func(context.Context, Ref) error { return nil }, func(context.Context, Ref, string) error { return nil }, func(path string) error {
		if path != filepath.Dir(filepath.Dir(base)) {
			t.Fatalf("expected existing parent, got %s", path)
		}
		return syscall.EXDEV
	})
	must(t, err)
	if _, err := s.Activate(t.Context(), pair("x"), false); !errors.Is(err, syscall.EXDEV) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Dir(base)); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
