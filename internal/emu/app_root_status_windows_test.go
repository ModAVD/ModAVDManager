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

// Even an explicit request skips the guest for an untouched switch.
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
	// A bad value blocks automatic action but cannot clear a prior revocation.
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = \"yes\"\n")
	if a := m.appRootStatus(ctx, in, p, true); queries != 3 || !a.CleanupPending || !a.SettingsInvalid {
		t.Fatalf("invalid value hid a pending cleanup: %+v, %d queries", a, queries)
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
	for _, state := range []string{appRootPending, appRootCleared + "10:20", appRootActive, ""} {
		if err := markAppRoot(in, state); err != nil {
			t.Fatal(err)
		}
		want := state != appRootActive && state != ""
		if a := m.appRootStatus(t.Context(), in, nil, false); a.Unreadable || !a.SettingsInvalid || a.CleanupPending != want {
			t.Fatalf("invalid config changed the obligation for %q: %+v", state, a)
		}
	}
	if err := markAppRoot(in, appRootActive); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = false\n")
	if a := m.appRootStatus(t.Context(), in, nil, false); a.Unreadable || a.SettingsInvalid || !a.CleanupPending {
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

func TestAppRootPollingDoesNotQueryPackages(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_app_root = true\n")
	q := host.Process{PID: 10, Created: 20}
	withVar(t, &qemuScan, func([]int) map[int]host.Process { return map[int]host.Process{in.Index: q} })
	withVar(t, &statusBooted, func(*Manager, context.Context, int) (bool, bool) { return true, true })
	queries := 0
	m.ADB.Exec = func(_ context.Context, args []string, out, stderr io.Writer) int {
		if strings.HasSuffix(strings.Join(args, " "), managerList) {
			queries++
			_, _ = io.WriteString(out, "package:"+managerPackage+"\n")
			return 0
		}
		t.Errorf("unexpected adb %q", args)
		return 1
	}
	// The List worker and Info use this same constructor. No real server.
	info := m.instanceInfo(t.Context(), in, &q, nil)
	if a := info.NextAppRoot; !info.Booted || a == nil || !a.Enabled || a.ManagerInstalled != nil || queries != 0 {
		t.Fatalf("list worker: %+v, queries=%d", a, queries)
	}
	got, err := m.Info(t.Context(), in.Index)
	if err != nil || !got.Booted || got.NextAppRoot.ManagerInstalled != nil || queries != 0 {
		t.Fatalf("info: %+v, err=%v queries=%d", got, err, queries)
	}
	a, err := m.AppRoot(t.Context(), in.Index, "status")
	if err != nil || a.ManagerInstalled == nil || !*a.ManagerInstalled || queries != 1 {
		t.Fatalf("explicit status: %+v, err=%v queries=%d", a, err, queries)
	}
}
