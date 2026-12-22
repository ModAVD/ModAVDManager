//go:build darwin && arm64 && cgo

package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"modavd/internal/emu/hostlaunch"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

func TestNextLaunchReservationIsNotAnOfflineInstance(t *testing.T) {
	m := bootTestManager(t)
	r := m.Root
	if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	const i = 1
	if m.nextLeasePresent(i) {
		t.Fatal("invented a reservation")
	}
	spawn := m.macNextSpawn(t.Context(), i, m.admitMacNext, func(string, []string, host.StartOptions) (host.Process, error) {
		t.Fatal("spawn despite failed admission")
		return host.Process{}, nil
	})
	reject := func() {
		t.Helper()
		if _, err := spawn(filepath.Join(r.EngineEmulatorDir(), "emulator"), nil, host.StartOptions{}); err == nil {
			t.Fatal("admitted a second launcher")
		}
	}
	reject() // no verified program or tools
	if m.nextLeasePresent(i) {
		t.Fatal("preflight failure left a reservation")
	}
	for _, dir := range []string{filepath.Join(r.AvdHome(), root.AvdName(i)+".avd"), r.EngineEmulatorDir(), r.CoreDir()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	l, err := r.NewNextLease(i)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.WriteNextLease(l); err != nil {
		t.Fatal(err)
	}
	unknown := errors.New("lost helper")
	if rollbackUnstarted(r, l, unknown) != unknown || !m.nextLeasePresent(i) {
		t.Fatal("ambiguous result released reservation")
	}
	cause := errs.Wrap(errs.LaunchFailed, errs.BeforeStart(os.ErrNotExist), "exec")
	replacement, err := r.NewNextLease(i)
	if err != nil {
		t.Fatal(err)
	}
	rollbackUnstarted(r, replacement, cause)
	if !m.nextLeasePresent(i) {
		t.Fatal("other launch cleared intent")
	}
	if err := rollbackUnstarted(r, l, cause); !errors.Is(err, os.ErrNotExist) || m.nextLeasePresent(i) {
		t.Fatalf("rollback: %v", err)
	}
	for _, phase := range []string{"intent", "launching"} {
		l.Phase = phase
		if phase == "launching" {
			l.Launcher = root.NextProcess{PID: 1234, Created: 10}
		}
		if err := r.WriteNextLease(l); err != nil {
			t.Fatal(err)
		}
		reject()
		if !m.nextLeasePresent(i) || nextVacant(r, i) == nil || nextReleased(r, l) {
			t.Fatalf("retired %s without a bound QEMU", phase)
		}
		if got, err := r.ReadNextLease(i); err != nil || got != l {
			t.Fatalf("lost %s reservation: %v", phase, err)
		}
	}
	if err := os.WriteFile(r.NextLeasePath(i), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	if !m.nextLeasePresent(i) || nextVacant(r, i) == nil {
		t.Fatal("treated invalid evidence as an offline instance")
	}
	if data, err := os.ReadFile(r.NextLeasePath(i)); err != nil || string(data) != "{" {
		t.Fatal("overwrote unreadable evidence")
	}
}

func TestNextNeverRemovesRunLock(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "hardware-qemu.ini.lock")
	if err := os.WriteFile(lock, []byte("0"), 0600); err != nil {
		t.Fatal(err)
	}
	if nextPortsAndLockFree(dir, 21000) {
		t.Fatal("ignored a leftover lock")
	}
	if data, err := os.ReadFile(lock); err != nil || string(data) != "0" {
		t.Fatal("modified a run lock")
	}
}

func TestMacNextSpawnRollbackAndRetry(t *testing.T) {
	m := bootTestManager(t)
	r := m.Root
	const i = 1
	if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(r.AvdHome(), root.AvdName(i)+".avd"), r.EngineEmulatorDir(), r.CoreDir()} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// No real guest, ADB server or SDK. Only substitute host admission and
	// exec. Both attempts go through Spawn and the actual lock and journal.
	exe := filepath.Join(r.EngineEmulatorDir(), "emulator")
	var ids []string
	admit := func(ctx context.Context, l root.NextLease, path string) error {
		if l.Instance != i || l.Phase != "intent" || path != exe || ctx.Err() != nil {
			t.Fatal("bad admission")
		}
		return nil
	}
	spawn := m.macNextSpawn(t.Context(), i, admit, func(path string, args []string, opt host.StartOptions) (host.Process, error) {
		l, err := r.ReadNextLease(i)
		if err != nil || path != exe || l.Phase != "intent" || !slices.Contains(opt.Env, root.LaunchIDEnv+"="+l.LaunchID) {
			t.Fatalf("missing intent at exec: %+v %v", l, err)
		}
		ids = append(ids, l.LaunchID)
		if len(ids) == 1 {
			return host.Process{}, errs.BeforeStart(os.ErrPermission)
		}
		return host.Process{PID: 12345, Created: 2222}, nil
	})
	run := func() (host.Process, error) {
		return hostlaunch.Spawn(t.Context(), r, i, hostlaunch.SpawnPlan{Engine: engine.Next, LogPath: filepath.Join(r.Dir, "logs", "boot.log")}, hostlaunch.SpawnEffects{
			Executable:  func(*root.Root, engine.Kind) string { return exe },
			Environment: func(*root.Root, bool, engine.Kind, int, string, ...string) ([]string, error) { return nil, nil },
			Start:       spawn,
		})
	}
	if _, err := run(); !errs.DidNotStart(err) || !errors.Is(err, os.ErrPermission) || errs.CodeOf(err) != errs.LaunchFailed || m.nextLeasePresent(i) {
		t.Fatalf("first exec: %v", err)
	}
	p, err := run()
	if err != nil || len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("retry: %v, ids %v", err, ids)
	}
	l, err := r.ReadNextLease(i)
	if err != nil || l.Phase != "launching" || l.Launcher != nextProcess(p) || l.LaunchID != ids[1] {
		t.Fatalf("retry journal: %+v %v", l, err)
	}
}

func TestMacNextRejectsInvalidBootIDBeforeADB(t *testing.T) {
	// No ADB client. Invalid IDs must return before opening either transport.
	for _, id := range []string{"", "not-a-uuid"} {
		if err := (&Manager{}).readyMacNext(t.Context(), 0, host.Process{}, id); errs.CodeOf(err) != errs.Busy {
			t.Fatalf("bad boot ID %q: %v", id, err)
		}
	}
}
