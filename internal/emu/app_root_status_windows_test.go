//go:build windows

package emu

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"modavd/internal/host"
	"modavd/internal/instsettings"
)

// Info is polled every few seconds: do not ask the guest about the Manager for
// every running Play instance. Only a switch that is on or a recorded app root
// state (a pending cleanup) needs the answer.
func TestAppRootStatusProbesOnlyWhenRelevant(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	ctx := t.Context()
	queries := 0
	m.ADB.Exec = func(_ context.Context, args []string, out, stderr io.Writer) int {
		if strings.HasSuffix(strings.Join(args, " "), managerList) {
			queries++
			return 0
		}
		t.Errorf("unexpected adb %q", args)
		return 1
	}
	p := &host.Process{PID: 10, Created: 20}
	if a := m.appRootStatus(ctx, in, p, true); queries != 0 || a.ManagerInstalled != nil {
		t.Fatalf("off with no state asked the guest: %+v, %d queries", a, queries)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = true\n")
	if a := m.appRootStatus(ctx, in, p, true); queries != 1 || a.ManagerInstalled == nil {
		t.Fatalf("on did not ask the guest: %+v, %d queries", a, queries)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = false\n")
	if err := markAppRoot(in, appRootPending); err != nil {
		t.Fatal(err)
	}
	if a := m.appRootStatus(ctx, in, p, true); queries != 2 || a.ManagerInstalled == nil || !a.CleanupPending {
		t.Fatalf("pending did not ask the guest: %+v, %d queries", a, queries)
	}
	// A value that was not understood leaves the switch at auto, but no cleanup is offered on that fallback: the
	// boot keeps the state (afterBootNext).
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = \"yes\"\n")
	if a := m.appRootStatus(ctx, in, p, true); queries != 3 || a.CleanupPending {
		t.Fatalf("invalid value offered a cleanup: %+v, %d queries", a, queries)
	}
}

// A manual status query asks the guest even when the switch is off and no
// state is recorded, unlike the periodic poll above. With adb answering
// normally that gives true or false; a shut-down instance stays unknown.
func TestAppRootStatusQueryProbesManager(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	i := in.Index
	ctx := t.Context()
	savedScan, savedBooted := qemuScan, statusBooted
	t.Cleanup(func() { qemuScan, statusBooted = savedScan, savedBooted })
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: {PID: 10, Created: 20}} }
	statusBooted = func(*Manager, context.Context, int) (bool, bool) { return true, true }
	present := true
	queries := 0
	m.ADB.Exec = func(_ context.Context, args []string, out, stderr io.Writer) int {
		if strings.HasSuffix(strings.Join(args, " "), managerList) {
			queries++
			if present {
				io.WriteString(out, "package:"+managerPackage+"\n")
			}
			return 0
		}
		t.Errorf("unexpected adb %q", args)
		return 1
	}
	for _, want := range []bool{true, false} {
		present = want
		a, err := m.AppRoot(ctx, i, "status")
		if err != nil || a == nil || a.ManagerInstalled == nil || *a.ManagerInstalled != want {
			t.Fatalf("manager present = %t: %+v, %v", want, a, err)
		}
	}
	if queries != 2 {
		t.Fatalf("the manual queries asked the guest %d times, want 2", queries)
	}
	// Shut down: no guest to ask, the answer stays unknown.
	qemuScan = func([]int) map[int]host.Process { return nil }
	if a, err := m.AppRoot(ctx, i, "status"); err != nil || a.ManagerInstalled != nil {
		t.Fatalf("offline query: %+v, %v", a, err)
	}
	if queries != 2 {
		t.Fatal("the offline query asked the guest")
	}
}

func TestAppRootStatusUnreadableSettings(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	if err := markAppRoot(in, appRootPending); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest\n")
	if a := m.appRootStatus(t.Context(), in, nil, false); a.Unreadable || a.CleanupPending {
		t.Fatalf("malformed settings offered cleanup or hid the readable state: %+v", a)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = false\n")
	if a := m.appRootStatus(t.Context(), in, nil, false); a.Unreadable || !a.CleanupPending {
		t.Fatalf("readable settings did not restore pending cleanup: %+v", a)
	}
}

// An unreadable state file does not prove that grants are gone: report it and
// offer no switch-off, which could only fail.
func TestAppRootStatusUnreadableState(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	if err := os.Mkdir(appRootPath(in), 0o755); err != nil {
		t.Fatal(err)
	}
	a := m.appRootStatus(t.Context(), in, nil, false)
	if !a.Unreadable || a.CleanupPending {
		t.Fatalf("%+v", a)
	}
}
