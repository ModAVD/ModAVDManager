//go:build (darwin && arm64 && cgo) || (linux && amd64)

package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func fixtureVolume(string) error { return nil }

func fixture(t *testing.T) *Store {
	t.Helper()
	return fixtureAt(t, t.TempDir())
}
func fixtureAt(t *testing.T, base string) *Store {
	t.Helper()
	s := &Store{base: base, volume: fixtureVolume, verify: func(context.Context, Ref) error { return nil }, trial: func(context.Context, Ref, string) error { return nil }, syncDir: syncDirectory}
	must(t, s.initialize())
	return s
}
func pair(v string) Ref {
	r, err := NewRef(hash([]byte("manager")), hash([]byte(v)))
	if err != nil {
		panic(err)
	}
	return r
}
func readState(t *testing.T, s *Store) *State {
	t.Helper()
	st, err := s.state()
	must(t, err)
	return st
}
func install(t *testing.T, s *Store, r Ref) Selection {
	t.Helper()
	must(t, s.register(t.Context(), r, false))
	result, err := s.Recover(t.Context())
	must(t, err)
	if result.Generation.ID != r.ID || result.Warning != "" {
		t.Fatalf("unexpected selection %+v", result)
	}
	return result
}
func contents(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return data
}

func TestRFCGenerationAndSchema(t *testing.T) {
	a, err := NewRef(strings.Repeat("a", 64), strings.Repeat("b", 64))
	must(t, err)
	if a.ID != "0cdb43ec4edb4064d731c3a4a000ab280da4f36438cf8c0928e5dc7d26dfa5de" {
		t.Fatal(a.ID)
	}
	s := fixture(t)
	install(t, s, a)
	must(t, s.register(t.Context(), pair("v2"), false))
	file := s.control(activeFile)
	orig := string(contents(t, file))
	for _, tc := range []struct{ from, to string }{
		{`"bad":[]`, `"bad":null`}, {`"bad":[]`, `"bad":[],"b\u0061d":[]`},
		{`"attempt_id":null,`, ""}, {`"attempts_started":0`, `"attempts_started":1.0`},
		{`"attempts_started":0`, `"attempts_started":1`}, {`"attempts_started":0`, `"attempts_started":null`},
		{`"active_commit_id"`, `"ACTIVE_COMMIT_ID"`}, {a.ID, hash(nil)}, {`"candidate":`, `"candidate":null,"x":`},
		{`"bad":[]`, `"bad":[],"ext":{"a":0,"a":1}`}, {`"active":`, `"active":null,"z":`},
		{`"schema_version":1`, `"schema_version":"1"`}, {`"bad":[]`, `"bad":[],"ext":"` + "\xff" + `"`},
	} {
		bad := strings.Replace(orig, tc.from, tc.to, 1)
		must(t, os.WriteFile(file, []byte(bad), 0600))
		if _, err = s.state(); err == nil {
			t.Errorf("accepted %s -> %s", tc.from, tc.to)
		}
	}
	must(t, os.WriteFile(file, []byte(orig+strings.Repeat(" ", maxRecord)), 0600))
	if _, err = s.state(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	ext := strings.ReplaceAll(orig, `"manager_id":`, `"new_ref":990000000000000001,"manager_id":`)
	ext = strings.Replace(ext, `"bad":[]`, `"bad":[],"extension":{"ok":true}`, 1)
	ext = strings.Replace(ext, `"candidate":`, `"x":true,"candidate":`, 1)
	must(t, os.WriteFile(file, []byte(ext), 0600))
	_, err = s.reserve(t.Context(), readState(t, s).Pending)
	must(t, err)
	updated := string(contents(t, file))
	if strings.Count(updated, `"new_ref":990000000000000001`) != 3 || !strings.Contains(updated, `"extension":{"ok":true}`) || !strings.Contains(updated, `"x":true`) {
		t.Fatal(updated)
	}
}

func TestReadOnlyResolveAndHealthyBootstrap(t *testing.T) {
	s := fixture(t)
	a := install(t, s, pair("a"))
	s.trial = func(context.Context, Ref, string) error { t.Fatal("unexpected trial"); return nil }
	s.verify = func(_ context.Context, r Ref) error {
		if r.ID != a.Generation.ID {
			t.Fatal("verified pending")
		}
		return nil
	}
	for _, pending := range []bool{false, true} {
		if pending {
			must(t, s.register(t.Context(), pair("b"), false))
		}
		before := map[string]os.FileInfo{}
		for _, f := range []string{activeFile, checkpointFile, stateLock, trialLock} {
			must(t, os.Chmod(s.control(f), 0400))
			info, err := os.Stat(s.control(f))
			must(t, err)
			before[f] = info
		}
		must(t, os.Chmod(s.control(""), 0500))
		resolve := s.Recover
		if pending {
			resolve = s.ResolveDefault
		}
		got, err := resolve(t.Context())
		must(t, err)
		if got.CommitID != a.CommitID {
			t.Fatal(got)
		}
		must(t, os.Chmod(s.control(""), 0700))
		for f, old := range before {
			now, err := os.Stat(s.control(f))
			must(t, err)
			if !os.SameFile(old, now) || now.ModTime() != old.ModTime() {
				t.Fatal("changed", f)
			}
			must(t, os.Chmod(s.control(f), 0600))
		}
	}
}

func TestInterruptedAndLateTrial(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	a := install(t, s, pair("a"))
	b := pair("b")
	must(t, s.register(ctx, b, false))
	first, err := s.reserve(ctx, readState(t, s).Pending)
	must(t, err)
	must(t, s.register(ctx, b, false))
	if err = s.register(ctx, pair("c"), false); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	s.trial = func(_ context.Context, r Ref, id string) error {
		live := readState(t, s)
		p := live.Pending
		if p.Attempts != 2 || p.OperationID != first.OperationID || id == *first.AttemptID || *p.AttemptID != id || *live.CommitID != a.CommitID {
			t.Fatal(p)
		}
		if _, err := s.commit(ctx, first); !errors.Is(err, ErrStale) {
			t.Fatal(err)
		}
		if _, err := s.Recover(ctx); !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		if _, err := s.ResolveDefault(ctx); err != nil {
			t.Fatal(err)
		}
		return nil
	}
	result, err := s.Recover(ctx)
	must(t, err)
	if result.Generation.ID != b.ID || result.CommitID == a.CommitID {
		t.Fatal(result)
	}
	if _, err = s.commit(ctx, first); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
}

func TestRejectThenRetryAndRollback(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	a := install(t, s, pair("a"))
	b := pair("b")
	calls := 0
	s.trial = func(context.Context, Ref, string) error { calls++; return context.DeadlineExceeded }
	must(t, s.register(ctx, b, false))
	old, err := s.Recover(ctx)
	must(t, err)
	st := readState(t, s)
	if calls != 2 || old.CommitID != a.CommitID || !st.bad(b.ID) || st.Pending != nil || st.Recovery != nil || st.LastKnownGood.ID != a.Generation.ID {
		t.Fatal(st)
	}
	if err = s.register(ctx, b, false); !errors.Is(err, ErrRejected) {
		t.Fatal(err)
	}
	must(t, s.register(ctx, b, true))
	s.trial = func(context.Context, Ref, string) error { return nil }
	next, err := s.Recover(ctx)
	must(t, err)
	st = readState(t, s)
	if st.bad(b.ID) || st.PreviousStable.ID != a.Generation.ID {
		t.Fatal(st)
	}
	for _, e := range []Evidence{"timeout", "workspace_config", "tcc", "port_conflict", "user_cancel", "workspace_protocol"} {
		if err = s.RecordActiveFault(ctx, b.ID, next.CommitID, e); !errors.Is(err, ErrInvalid) {
			t.Fatal(e, err)
		}
	}
	must(t, s.RecordActiveFault(ctx, b.ID, next.CommitID, Crash))
	recorded := readState(t, s)
	must(t, s.RecordActiveFault(ctx, b.ID, next.CommitID, Crash))
	if readState(t, s).RecordID != recorded.RecordID {
		t.Fatal("not idempotent")
	}
	if _, err = s.ResolveDefault(ctx); !errors.Is(err, ErrBlocked) {
		t.Fatal(err)
	}
	s.trial = func(context.Context, Ref, string) error {
		st := readState(t, s)
		if st.Pending.Kind != "rollback" || st.Recovery.Attempts != 1 {
			t.Fatal(st)
		}
		return nil
	}
	result, err := s.Recover(ctx)
	must(t, err)
	st = readState(t, s)
	if result.Generation.ID != a.Generation.ID || result.CommitID == a.CommitID || st.PreviousStable != nil || !st.bad(b.ID) || st.Recovery != nil {
		t.Fatal(st)
	}
	if err = s.RecordActiveFault(ctx, a.Generation.ID, a.CommitID, Crash); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	if readState(t, s).RecordID != st.RecordID {
		t.Fatal("stale fault changed record")
	}
}

func TestSchemaGuardAndRecoveryFromCheckpoint(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	active := install(t, s, pair("a"))
	for _, name := range []string{checkpointFile, activeFile} {
		file := s.control(name)
		orig := contents(t, file)
		future := []byte(`{"schema_version":2,"novel":true}`)
		must(t, os.WriteFile(file, future, 0600))
		_, err := s.ResolveDefault(ctx)
		if (name == checkpointFile) != (err == nil) {
			t.Fatal(name, err)
		}
		if err = s.register(ctx, pair("new"), false); !errors.Is(err, ErrUpgrade) {
			t.Fatal(err)
		}
		if !bytes.Equal(contents(t, file), future) {
			t.Fatal("overwrote new schema")
		}
		must(t, os.WriteFile(file, orig, 0600))
	}
	corrupt := []byte(`{"schema_version":1,"active":true}`)
	must(t, os.WriteFile(s.control(activeFile), corrupt, 0600))
	if _, err := s.ResolveDefault(ctx); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	s.trial = func(context.Context, Ref, string) error {
		st := readState(t, s)
		if st.Active != nil || st.Pending.Kind != "rollback" || st.Recovery.Attempts != 1 {
			t.Fatal(st)
		}
		return nil
	}
	got, err := s.Recover(ctx)
	must(t, err)
	backup, err := filepath.Glob(s.control("damaged-*.json"))
	must(t, err)
	if len(backup) != 1 || !bytes.Equal(contents(t, backup[0]), corrupt) || got.CommitID == active.CommitID {
		t.Fatal(got, backup)
	}
}

func TestDurabilityAndCheckpointLag(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	a := install(t, s, pair("a"))
	var calls int
	s.syncDir = func(path string) error {
		calls++
		if calls == 2 {
			return syscall.EIO
		}
		return syncDirectory(path)
	}
	must(t, s.register(ctx, pair("b"), false))
	if calls != 3 {
		t.Fatal("no confirmation")
	}
	s.syncDir = func(path string) error {
		s.syncDir = func(string) error { return syscall.EIO }
		return syncDirectory(path)
	}
	s.trial = func(context.Context, Ref, string) error { t.Fatal("unconfirmed trial"); return nil }
	if _, err := s.Recover(ctx); !errors.Is(err, ErrUnconfirmed) {
		t.Fatal(err)
	}
	if _, err := s.Recover(ctx); !errors.Is(err, ErrUnconfirmed) {
		t.Fatal(err)
	}
	if st := readState(t, s); st.Pending.Attempts != 1 || *st.CommitID != a.CommitID {
		t.Fatal(st)
	}
	s.syncDir = syncDirectory
	s.trial = func(context.Context, Ref, string) error {
		synced := 0
		s.syncDir = func(path string) error {
			synced++
			if synced == 3 {
				return syscall.EIO
			}
			return syncDirectory(path)
		}
		return nil
	}
	got, err := s.Recover(ctx)
	must(t, err)
	if got.Warning != "checkpoint_not_refreshed" || got.CommitID == a.CommitID {
		t.Fatal(got)
	}
	st, err := s.ResolveDefault(ctx)
	must(t, err)
	if st.CommitID != got.CommitID {
		t.Fatal(st)
	}
}

func TestPersistedRecoveryBudget(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	install(t, s, pair("a"))
	b := install(t, s, pair("b"))
	must(t, s.RecordActiveFault(ctx, b.Generation.ID, b.CommitID, Loader))
	must(t, s.change(ctx, func(st *State) (bool, error) {
		st.Recovery = &Recovery{RoundID: newID(), Attempts: 3}
		return true, nil
	}))
	count := 0
	s.trial = func(context.Context, Ref, string) error { count++; return context.DeadlineExceeded }
	for range 2 {
		if _, err := s.Recover(ctx); !errors.Is(err, ErrBlocked) {
			t.Fatal(err)
		}
	}
	st := readState(t, s)
	if count != 1 || st.Pending != nil || st.Recovery.Attempts != 4 || len(st.Bad) != 2 {
		t.Fatal(count, st)
	}
}

func TestLockAndFileGuards(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	a := install(t, s, pair("a"))
	lock, err := s.lock(ctx, stateLock)
	must(t, err)
	defer lock.Close()
	s.lockWait = time.Millisecond
	if err = s.RecordActiveFault(ctx, a.Generation.ID, a.CommitID, Crash); !errors.Is(err, ErrFaultWrite) || !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	file := s.control(activeFile)
	must(t, os.Rename(file, file+".backup"))
	must(t, os.Symlink(file+".backup", file))
	if _, err = s.state(); err == nil {
		t.Fatal("accepted symlink")
	}
	var v map[string]any
	must(t, json.Unmarshal(contents(t, file+".backup"), &v))
	if len(v["bad"].([]any)) != 0 {
		t.Fatal(v)
	}
}

func TestNoGlobalFaultForLocalFailures(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	install(t, s, pair("healthy"))
	before := contents(t, s.control(activeFile))
	for _, err := range []error{os.ErrPermission, syscall.ENOSPC, context.Canceled, context.DeadlineExceeded, errors.New("workspace config invalid")} {
		s.verify = func(context.Context, Ref) error { return err }
		if _, got := s.Recover(ctx); !errors.Is(got, err) {
			t.Fatal(got)
		}
		if !bytes.Equal(before, contents(t, s.control(activeFile))) {
			t.Fatal("unexpected global fault", err)
		}
	}
}

func TestBeforeRenameFailureKeepsOriginal(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	install(t, s, pair("healthy"))
	before := contents(t, s.control(activeFile))
	err := s.change(ctx, func(st *State) (bool, error) {
		st.extra["oversize"] = json.RawMessage(`"` + strings.Repeat("x", maxRecord) + `"`)
		return true, nil
	})
	if !errors.Is(err, ErrInvalid) || !bytes.Equal(before, contents(t, s.control(activeFile))) {
		t.Fatal(err)
	}
}

func TestRepeatedCommitAndHardFailure(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	a := install(t, s, pair("a"))
	must(t, s.register(ctx, a.Generation, true))
	active, err := s.Recover(ctx)
	must(t, err)
	if active.CommitID == a.CommitID {
		t.Fatal("commit id reused")
	}
	if err = s.RecordActiveFault(ctx, a.Generation.ID, a.CommitID, Crash); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	b := pair("b")
	must(t, s.register(ctx, b, false))
	calls := 0
	s.trial = func(context.Context, Ref, string) error { calls++; return Protocol }
	got, err := s.Recover(ctx)
	must(t, err)
	if calls != 1 || got.CommitID != active.CommitID || !readState(t, s).bad(b.ID) {
		t.Fatal(calls, got)
	}
}

func TestSameGenerationTimeoutKeepsHealthyCommit(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	a := install(t, s, pair("a"))
	s.trial = func(context.Context, Ref, string) error { return context.DeadlineExceeded }
	got, err := s.Activate(ctx, a.Generation, true)
	if !errors.Is(err, ErrRejected) || got.CommitID != a.CommitID || got.Warning != "candidate_rejected" {
		t.Fatalf("failed retry must keep the old selection: %+v %v", got, err)
	}
	st := readState(t, s)
	if st.Pending != nil || st.bad(a.Generation.ID) {
		t.Fatal(st)
	}
	reopened := fixtureAt(t, s.base)
	defaultPair, err := reopened.ResolveDefault(ctx)
	must(t, err)
	if defaultPair.CommitID != a.CommitID {
		t.Fatal(defaultPair)
	}
	// An explicit fault remains actionable even on the same generation.
	reopened.trial = func(context.Context, Ref, string) error { return Crash }
	if _, err = reopened.Activate(ctx, a.Generation, true); !errors.Is(err, ErrBlocked) || !readState(t, reopened).bad(a.Generation.ID) {
		t.Fatal("confirmed crash must block the active generation", err)
	}
}

func TestConcurrentActiveFaultKeepsVerifiedFallback(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	a := install(t, s, pair("a"))
	b := install(t, s, pair("b"))
	c := pair("c")
	// Report B's fault after it passed validation but before C commits.
	reported := false
	s.verify = func(ctx context.Context, r Ref) error {
		if r.ID == b.Generation.ID && !reported {
			reported = true
			must(t, s.RecordActiveFault(ctx, r.ID, b.CommitID, Crash))
		}
		return nil
	}
	active, err := s.Activate(ctx, c, false)
	must(t, err)
	if !reported || active.Generation.ID != c.ID {
		t.Fatal(active)
	}
	must(t, s.RecordActiveFault(ctx, c.ID, active.CommitID, Loader))
	recovered, err := s.Recover(ctx)
	must(t, err)
	if recovered.Generation.ID != a.Generation.ID {
		t.Fatal(recovered)
	}
}

func TestPayloadChangedDuringTrial(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	old := install(t, s, pair("old"))
	next := pair("new")
	must(t, s.register(ctx, next, false))
	changed := false
	s.verify = func(_ context.Context, r Ref) error {
		if changed && r.ID == next.ID {
			return Payload
		}
		return nil
	}
	s.trial = func(context.Context, Ref, string) error { changed = true; return nil }
	got, err := s.Recover(ctx)
	must(t, err)
	if got.CommitID != old.CommitID || !readState(t, s).bad(next.ID) {
		t.Fatal(got)
	}
}

func TestInstallCannotRecreateLiveLock(t *testing.T) {
	s := fixture(t)
	install(t, s, pair("a"))
	lock, err := s.lock(t.Context(), stateLock)
	must(t, err)
	defer lock.Close()
	must(t, os.Remove(s.control(stateLock)))
	if err = s.initialize(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("recreated missing state.lock", err)
	}
}

func TestActivateAcrossReopens(t *testing.T) {
	ctx := t.Context()
	base := filepath.Join(t.TempDir(), "home")
	verify := func(context.Context, Ref) error { return nil }
	attempts := 0
	trial := func(ctx context.Context, r Ref, id string) error {
		attempts++
		if !uuid.MatchString(id) {
			t.Fatal("missing attempt ID")
		}
		if attempts == 2 {
			return Protocol
		}
		return nil
	}
	s, err := OpenStore(base, verify, trial, fixtureVolume)
	must(t, err)
	if _, err = os.Stat(base); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("opening the store changed the filesystem", err)
	}
	a, b := pair("one"), pair("two")
	active, err := s.Activate(ctx, a, false)
	must(t, err)
	unchanged, err := s.Activate(ctx, a, false)
	must(t, err)
	if unchanged.CommitID != active.CommitID || attempts != 1 {
		t.Fatal("repeated activation repeated the trial")
	}
	fallback, err := s.Activate(ctx, b, false)
	if !errors.Is(err, ErrRejected) || fallback.CommitID != active.CommitID {
		t.Fatal(fallback, err)
	}
	s, err = OpenStore(base, verify, trial, fixtureVolume)
	must(t, err)
	if _, err = s.Activate(ctx, b, false); !errors.Is(err, ErrRejected) || attempts != 2 {
		t.Fatal("rejected pair retried without permission", err)
	}
	next, err := s.Activate(ctx, b, true)
	must(t, err)
	if next.Generation.ID != b.ID || next.CommitID == active.CommitID || attempts != 3 {
		t.Fatal(next, attempts)
	}
	must(t, os.Remove(s.control(activeFile)))
	if _, err = s.Activate(ctx, a, false); !errors.Is(err, ErrBlocked) {
		t.Fatal("missing active record must be recovered first", err)
	}
	restored, err := s.Recover(ctx)
	must(t, err)
	if restored.Generation.ID != b.ID {
		t.Fatal(restored)
	}
}

func TestOpenStoreRequiresChecks(t *testing.T) {
	base := t.TempDir()
	verify := func(context.Context, Ref) error { return nil }
	trial := func(context.Context, Ref, string) error { return nil }
	if _, err := OpenStore(base, nil, trial, fixtureVolume); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := OpenStore(base, verify, nil, fixtureVolume); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := OpenStore("relative", verify, trial, fixtureVolume); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestStoragePolicyPrecedesControlFiles(t *testing.T) {
	base := t.TempDir()
	verify := func(context.Context, Ref) error { t.Fatal("verified before volume check"); return nil }
	trial := func(context.Context, Ref, string) error { t.Fatal("launched before volume check"); return nil }
	if _, err := OpenStore(base, verify, trial, nil); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	checked := 0
	store, err := OpenStore(base, verify, trial, func(path string) error {
		if path != base {
			t.Fatalf("checked unexpected directory %q", path)
		}
		checked++
		return syscall.EXDEV
	})
	must(t, err)
	if checked != 0 {
		t.Fatal("opening a store performed I/O")
	}
	if _, err = store.Activate(t.Context(), pair("first"), false); !errors.Is(err, syscall.EXDEV) || checked != 1 {
		t.Fatal(err, checked)
	}
	if _, err = os.Lstat(filepath.Join(base, "control")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected volume gained a control directory", err)
	}
}
