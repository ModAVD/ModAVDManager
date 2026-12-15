//go:build windows

package emu

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/engine"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/lnkfix"
	"modavd/internal/win"
)

// Bluetooth setup is once per instance. Automatic trim is due on both
// the first and later launches, but never when merely adopting a boot.
func TestAfterBootNextInit(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(r.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, r, spec)
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next, Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	failBluetooth := false
	var commands []string
	m.ADB.Exec = func(_ context.Context, args []string, stdout, _ io.Writer) int {
		cmd := strings.Join(args, " ")
		commands = append(commands, cmd)
		if args[len(args)-1] == "su 0 sh -c '"+nextDiscardProbe+"'" {
			fmt.Fprintln(stdout, 4096)
		}
		if failBluetooth && strings.Contains(cmd, "svc bluetooth disable") {
			return 1
		}
		return 0
	}
	q := win.Process{PID: 4242, Created: 1234}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return q, true, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	mode := setupLaunched
	run := func() {
		t.Helper()
		if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), mode, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(sub string) int {
		n := 0
		for _, c := range commands {
			if strings.Contains(c, sub) {
				n++
			}
		}
		return n
	}
	run()
	if meta := m.Root.InstanceMeta(i); meta == nil || !jsonTruthy(meta.Get("initialized")) {
		t.Fatalf("not initialized after the first boot: %v", m.Root.InstanceMeta(i))
	}
	if count("svc bluetooth disable") != 1 {
		t.Fatalf("guest commands = %q, want the Bluetooth disable", commands)
	}

	// A later boot does not repeat Bluetooth setup (the linker step runs on every boot,
	// covered by TestAfterBootNextLinkerAlias).
	run()
	if count("svc bluetooth disable") != 1 {
		t.Errorf("the second boot ran the setup again: %q", commands)
	}

	if count("sm idle-maint run") != 1 || !r.InstanceMeta(i).Has(diskTrimAtKey) {
		t.Fatalf("want one trim across two launches: %q", commands)
	}
	if err := m.writeDiskTrimAt(ctx, i, time.Now().Add(-autoTrimInterval).Unix()); err != nil {
		t.Fatal(err)
	}
	mode = setupAdopted
	run()
	if count("sm idle-maint run") != 1 {
		t.Fatal("trimmed an adopted boot")
	}
	mode = setupLaunched
	run()
	if count("sm idle-maint run") != 2 {
		t.Fatal("missed trim after the interval")
	}

	// A failed Bluetooth disable leaves it uninitialized, for the next boot.
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(false)}); err != nil {
		t.Fatal(err)
	}
	failBluetooth = true
	run()
	if meta := m.Root.InstanceMeta(i); jsonTruthy(meta.Get("initialized")) {
		t.Error("initialized although the Bluetooth disable failed")
	}
}

// linkerBootFake answers the linker64 alias step's guest commands through adb.Client.Exec: a synthetic API 37
// linker comes from "pull", the mount is accepted and its hash verifies. noRoot makes the probe say su is not root.
type linkerBootFake struct {
	orig   []byte
	fix    string
	noRoot bool
	// badCheck: after the mount, the hash check answers neither the original nor the copy, so the step cannot tell
	// whether the mount is in effect.
	badCheck bool
	cmds     []string
}

// count is how many recorded commands contain sub.
func (f *linkerBootFake) count(sub string) int {
	n := 0
	for _, c := range f.cmds {
		if strings.Contains(c, sub) {
			n++
		}
	}
	return n
}

func (f *linkerBootFake) exec(_ context.Context, args []string, stdout, _ io.Writer) int {
	f.cmds = append(f.cmds, strings.Join(args, " "))
	rest := args
	for len(rest) >= 2 && (rest[0] == "-P" || rest[0] == "-s") {
		rest = rest[2:]
	}
	if len(rest) == 0 {
		return 0
	}
	if rest[0] == "shell" && len(rest) > 1 {
		cmd := strings.Join(rest[1:], " ")
		switch {
		case cmd == "svc bluetooth disable":
		case cmd == linkerProbeScript:
			uid := "0"
			if f.noRoot {
				uid = "2000"
			}
			fmt.Fprintf(stdout, "zygote=4321\nuid=%s\nnsenter=/system/bin/nsenter\n", uid)
		case cmd == linkerStateScript:
			fmt.Fprintf(stdout, "orig=%s\nalias=\n", guestpatch.SHA256Hex(f.orig))
		case cmd == linkerLabelCommand:
		case strings.Contains(cmd, " mount -o bind "):
		case strings.Contains(cmd, " -m -- sha256sum "):
			got := f.fix
			if f.badCheck {
				got = strings.Repeat("1", 64)
			}
			fmt.Fprintf(stdout, "%s  %s\n", got, linkerImagePath)
		}
		return 0
	}
	switch rest[0] {
	case "pull":
		if len(rest) == 3 {
			if err := os.WriteFile(rest[2], f.orig, 0o644); err != nil {
				return 1
			}
		}
	case "push":
	}
	return 0
}

// TestAfterBootNextLinkerAlias: a next instance mounts the linker64 symbol-name alias on every boot, not only the
// first one (a mount does not survive a reboot), and a failing step is only logged: the boot and the init record go
// on. An unconfirmed mount is different: it is carried to the start's interception and is not recorded as a
// finished initial setup.
func TestAfterBootNextLinkerAlias(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(r.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, r, spec)
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Engine: engine.Next, Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	orig := buildLinkerELF(t, api37Names...).data
	want, _, err := lnkfix.Patch(orig)
	if err != nil {
		t.Fatal(err)
	}
	f := &linkerBootFake{orig: orig, fix: guestpatch.SHA256Hex(want)}
	m.ADB.Exec = f.exec
	q := win.Process{PID: 4242, Created: 1234}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return q, true, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	run := func() afterBootResult {
		t.Helper()
		r, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	run()
	if n := f.count(" mount -o bind "); n != 1 {
		t.Fatalf("first boot: %d mount commands, want 1: %q", n, f.cmds)
	}
	if n := f.count(" -m -- sha256sum "); n != 1 {
		t.Errorf("first boot did not verify the mounted linker: %q", f.cmds)
	}
	run()
	if n := f.count(" mount -o bind "); n != 2 {
		t.Errorf("second boot: %d mount commands, want 2 (mounted again): %q", n, f.cmds)
	}
	// No root: the step logs it and gives up, the boot is still no failure.
	f.noRoot = true
	run()
	if n := f.count(" mount -o bind "); n != 2 {
		t.Errorf("failed step mounted anyway: %q", f.cmds)
	}
	// The mount was sent but the check could not confirm it: the result says so, so the start's interception does
	// not report the instance as ready, and a first-boot setup is not recorded as finished.
	f.noRoot = false
	f.badCheck = true
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(false)}); err != nil {
		t.Fatal(err)
	}
	if r := run(); !r.LinkerAliasUnknown {
		t.Error("an unconfirmed linker mount was not passed to the start's interception")
	}
	if n := f.count(" mount -o bind "); n != 3 {
		t.Errorf("unconfirmed step did not send the mount: %q", f.cmds)
	}
	if meta := m.Root.InstanceMeta(i); meta == nil || jsonTruthy(meta.Get("initialized")) {
		t.Errorf("an unconfirmed linker mount wrote the init as finished: %v", m.Root.InstanceMeta(i))
	}
}

// TestClassicBootNoLinkerAlias: the classic engine's image is API 34, so the
// linker step its after-boot path runs in 0a+ does nothing: a classic boot
// issues no linker command at all.
func TestClassicBootNoLinkerAlias(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	f := &linkerBootFake{orig: buildLinkerELF(t, api37Names...).data, fix: strings.Repeat("0", 64)}
	m.ADB.Exec = f.exec
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	if linkerAliasApplies(inst) {
		t.Fatal("the classic image must not get the linker step")
	}
	m.EnsureLinkerAlias(context.Background(), inst)
	if len(f.cmds) != 0 {
		t.Errorf("classic issued linker commands: %q", f.cmds)
	}
	// The classic boot path runs the same step inside 0a+. Run it with a
	// deadline: the later waits are not what this test is about, and the step
	// in question is among the first.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	q := win.Process{PID: 4242, Created: 1234}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return q, true, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	_, _ = m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{})
	if n := f.count("linker64.alias"); n != 0 {
		t.Errorf("classic boot issued linker commands: %q", f.cmds)
	}
}
