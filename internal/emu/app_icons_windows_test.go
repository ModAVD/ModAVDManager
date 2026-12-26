//go:build windows

package emu

import (
	"context"
	"strconv"
	"testing"
	"time"

	"modavd/internal/appicons"
	"modavd/internal/errs"
	"modavd/internal/pagestate"
)

// A copy takes the source's app list with it, and deleting an instance forgets its own only.
func TestAppListFollowsCloneAndDelete(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	owner, ok := appicons.Owner(m.Root, 0)
	if !ok {
		t.Fatal("no instance 0")
	}
	if _, err := appicons.Save(m.Root, 0, owner, []appicons.App{{Package: "com.example.game", Name: "Game"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	res, err := m.Clone(context.Background(), 0, CloneRequest{})
	if err != nil {
		t.Fatal(err)
	}
	dst := res.Instance.Index
	t.Setenv("LOCALAPPDATA", t.TempDir()) // page-state.json of this test alone
	chosen := map[string][]string{"0": {"com.example.game"}, strconv.Itoa(dst): {"com.example.game"}}
	if _, err := pagestate.Save(m.Root.Dir, pagestate.Change{Apps: chosen}); err != nil {
		t.Fatal(err)
	}
	kept := func(want int) {
		t.Helper()
		if s, err := pagestate.Load(m.Root.Dir); err != nil || len(s.Apps) != want {
			t.Fatalf("page state: %+v, %v, want the apps of %d instances", s.Apps, err, want)
		}
	}
	// a delete that fails forgets nothing
	lock, err := m.tryInstanceLock(0, "start", "正在启动")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Delete(context.Background(), 0); errs.CodeOf(err) != errs.Busy {
		t.Fatal(err)
	}
	lock.Unlock()
	kept(2)
	if l := appicons.Load(m.Root, dst); len(l.Apps) != 1 || l.Apps[0].Name != "Game" || l.At == "" {
		t.Fatalf("copy's list: %+v", l)
	}
	if _, err := m.Delete(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if l := appicons.Load(m.Root, 0); l.At != "" {
		t.Fatalf("deleted instance's list: %+v", l)
	}
	if l := appicons.Load(m.Root, dst); len(l.Apps) != 1 {
		t.Fatalf("copy's list after deleting the source: %+v", l)
	}
	kept(1) // the copy's choice stays
}
