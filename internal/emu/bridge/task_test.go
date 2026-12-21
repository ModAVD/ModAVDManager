package bridge

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestRestartDoesNotReviveStoppedInstance(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	held, running := true, false
	store := BootStore{Root: r, Log: logx.Nop(), TaskHeld: func(int) bool { return held }, WriteAtomic: func(p string, b []byte, _ string) error { return os.WriteFile(p, b, 0o644) }}
	path := filepath.Join(r.AvdHome(), "restart.lock")
	lock := func() (*host.FileLock, bool, error) { return host.TryLock(path) }
	var got []contract.Progress
	job := NewTask(1, store, contract.BridgeBootState{Round: "round", Step: "launch"}, func(p contract.Progress) { got = append(got, p) }, lock, func() (bool, error) { return running, nil })
	job.Publish()
	if _, ok := store.Read(1); !ok {
		t.Fatal("live task not readable")
	}
	held = false
	if _, ok := store.Read(1); ok {
		t.Fatal("stale task is visible")
	}
	held = true
	if err := job.Restart(); errs.CodeOf(err) != errs.Canceled || job.State().Restarting {
		t.Fatalf("restarted stopped instance: %v", err)
	}
	l, ok, err := lock()
	if err != nil || !ok {
		t.Fatalf("restart lock leaked: %v", err)
	}
	l.Unlock()
	running = true
	job.Prepare(true)
	job.Progress(contract.Progress{Step: "boot", Done: 950})
	if got[0].Done != 475 {
		t.Fatalf("unscaled progress: %+v", got)
	}
	if err := job.Restart(); err != nil {
		t.Fatal(err)
	}
	if !job.State().Restarting {
		t.Fatal("no restart state")
	}
	if l, ok, err := lock(); err != nil || ok {
		if ok {
			l.Unlock()
		}
		t.Fatalf("restart not locked: %v %v", ok, err)
	}
	job.Progress(contract.Progress{Step: "done", Done: 1000})
	if last := got[len(got)-1]; last.Step == "done" || last.Done == 1000 {
		t.Fatalf("a child boot completed the task: %+v", last)
	}
	job.Complete(1)
	if last := got[len(got)-1]; last.Step != "done" || last.Done != 1000 {
		t.Fatalf("task did not complete: %+v", last)
	}
	job.ReleaseRestart()
	store.Clear(1)
	if _, ok := store.Read(1); ok {
		t.Fatal("completed task is visible")
	}
}
