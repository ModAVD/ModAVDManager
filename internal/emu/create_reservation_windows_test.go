//go:build windows

package emu

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
)

func TestCreateReservationKeepsBatchSlots(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	indexes, err := m.FreeIndexes(3)
	if err != nil {
		t.Fatal(err)
	}
	reservations, err := m.ReserveCreateIndexes(t.Context(), indexes)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range reservations {
		defer r.Release()
	}
	other := New(m.Root, logx.Nop())
	for _, i := range indexes {
		if !m.creationAttempt().Held(i) || m.Root.HasInstanceMeta(i) || fileOrDirExists(avd.Dir(m.Root, i)) {
			t.Fatalf("queued slot %d is not solely an owned lock", i)
		}
		_, err = other.Create(t.Context(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &i})
		if errs.CodeOf(err) != errs.Busy {
			t.Fatalf("external explicit create accepted %d: %v", i, err)
		}
	}
	if _, err = m.Create(t.Context(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &indexes[0], Reservation: reservations[0]}); err != nil {
		t.Fatalf("worker failed to consume its already-held lock: %v", err)
	}
	if m.creationAttempt().Held(indexes[0]) {
		t.Fatal("completed worker kept lock")
	}
	next, err := other.FreeIndex()
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range indexes {
		if next == i {
			t.Fatalf("free selected queued slot %d", i)
		}
	}
	result, err := other.Clone(t.Context(), 0, CloneRequest{Title: "independent copy"})
	if err != nil || result == nil || result.Instance.Index != next {
		t.Fatalf("copy result %+v %v", result, err)
	}
	for _, i := range indexes[1:] {
		if !m.creationAttempt().Held(i) {
			t.Fatalf("copy stole queued slot %d", i)
		}
	}
	// Cancel the unused reservation. A caller explicitly requesting that number
	// can now create it. The other still-queued slot remains protected.
	reservations[1].Release()
	if m.creationAttempt().Held(indexes[1]) || !m.creationAttempt().Held(indexes[2]) {
		t.Fatal("cancel released the wrong slots")
	}
	if _, err = other.Create(t.Context(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &indexes[1]}); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Create(t.Context(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &indexes[2], Reservation: reservations[2]}); err != nil {
		t.Fatal(err)
	}
	for _, i := range indexes {
		if m.creationAttempt().Held(i) {
			t.Fatalf("finished slot %d kept reservation", i)
		}
	}
}

func TestCreateReservationsAllOrNone(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	indexes, err := m.FreeIndexes(3)
	if err != nil {
		t.Fatal(err)
	}
	existing, err := m.ReserveCreateIndexes(t.Context(), indexes[1:2])
	if err != nil {
		t.Fatal(err)
	}
	defer existing[0].Release()
	if _, err = m.ReserveCreateIndexes(t.Context(), indexes); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("second admission: %v", err)
	}
	if m.creationAttempt().Held(indexes[0]) || !m.creationAttempt().Held(indexes[1]) || m.creationAttempt().Held(indexes[2]) {
		t.Fatal("failed reservation released another owner or retained an earlier slot")
	}
	existing[0].Release()
	// Ordinary incomplete files remain incomplete, not an active operation.
	if err = os.MkdirAll(avd.Dir(m.Root, indexes[1]), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = m.ReserveCreateIndexes(t.Context(), indexes); errs.CodeOf(err) != errs.AlreadyExists {
		t.Fatalf("occupied slot: %v", err)
	}
	for _, i := range indexes {
		if m.creationAttempt().Held(i) {
			t.Fatalf("failed admission retained %d", i)
		}
	}
	if _, err = m.Create(t.Context(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &indexes[1]}); errs.CodeOf(err) != errs.AlreadyExists || errs.As(err).Advice == "" {
		t.Fatalf("ordinary abandoned directory classification changed: %v", err)
	}
}

func TestReservationIsCrossProcess(t *testing.T) {
	const pathEnv = "MODAVD_TEST_CREATE_RESERVATION_PATH"
	const modeEnv = "MODAVD_TEST_CREATE_RESERVATION_MODE"
	if path := os.Getenv(pathEnv); path != "" {
		lock, ok, err := host.TryLock(path)
		if err != nil || ok != (os.Getenv(modeEnv) == "free") {
			t.Fatalf("native child TryLock: %v %v", ok, err)
		}
		if ok {
			lock.Unlock()
		}
		return
	}
	m, _, _ := cloneTestSetup(t)
	i, err := m.FreeIndex()
	if err != nil {
		t.Fatal(err)
	}
	reservations, err := m.ReserveCreateIndexes(t.Context(), []int{i})
	if err != nil {
		t.Fatal(err)
	}
	defer reservations[0].Release()
	path := m.lockPath(i, "create")
	if !filepath.IsAbs(path) {
		t.Fatal("expected private absolute lock path")
	}
	run := func(mode string) {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestReservationIsCrossProcess$")
		cmd.Env = append(os.Environ(), pathEnv+"="+path, modeEnv+"="+mode)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child %s: %v %s", mode, err, out)
		}
	}
	run("busy")
	reservations[0].Release()
	run("free")
}
