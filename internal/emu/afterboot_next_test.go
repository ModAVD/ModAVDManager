//go:build windows

package emu

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/lnkfix"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/win"
)

// Bluetooth setup is once per instance. The first setup of an instance leaves
// the automatic trim out (a fresh disk has nothing to reclaim, and create's
// deadline covers that boot); later launches trim, but never a mere adopt.
func TestAfterBootNextInit(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	fakeNextQemu(t)
	fastDebloatWait(t)
	f := &nextBootFake{discard: 4096}
	m.ADB.Exec = f.exec
	mode := setupLaunched
	run := func() {
		t.Helper()
		if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), mode, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if meta := m.Root.InstanceMeta(i); meta == nil || !jsonTruthy(meta.Get("initialized")) {
		t.Fatalf("not initialized after the first boot: %v", m.Root.InstanceMeta(i))
	}
	if f.count("svc bluetooth disable") != 1 {
		t.Fatalf("guest commands = %q, want the Bluetooth disable", f.cmds)
	}

	// A later boot does not repeat Bluetooth setup (the linker step runs on every boot,
	// covered by TestAfterBootNextLinkerAlias).
	run()
	if f.count("svc bluetooth disable") != 1 {
		t.Errorf("the second boot ran the setup again: %q", f.cmds)
	}

	if f.countExact("su 0 sh -c 'sm idle-maint run'") != 1 || !r.InstanceMeta(i).Has(diskTrimAtKey) {
		t.Fatalf("want one trim across two launches: %q", f.cmds)
	}
	if err := m.writeDiskTrimAt(ctx, i, time.Now().Add(-autoTrimInterval).Unix()); err != nil {
		t.Fatal(err)
	}
	mode = setupAdopted
	run()
	if f.count("sm idle-maint run") != 1 {
		t.Fatal("trimmed an adopted boot")
	}
	mode = setupLaunched
	run()
	if f.count("sm idle-maint run") != 2 {
		t.Fatal("missed trim after the interval")
	}

	// A failed Bluetooth disable leaves it uninitialized, for the next boot.
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(false)}); err != nil {
		t.Fatal(err)
	}
	f.fail = append(f.fail, "svc bluetooth disable")
	run()
	if meta := m.Root.InstanceMeta(i); jsonTruthy(meta.Get("initialized")) {
		t.Error("initialized although the Bluetooth disable failed")
	}
}

// Without the running process there is no identity to record an app root
// revocation under: the pending record is kept and the boot goes on.
func TestAfterBootNextNoProcessKeepsAppRoot(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	fastDebloatWait(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if err := m.writeInitMeta(inst.Index, true, "pixel", "", false, "", nil); err != nil {
		t.Fatal(err)
	}
	m.recordNextDebloatVersion(inst.Index)
	if err := markAppRoot(inst, appRootPending); err != nil {
		t.Fatal(err)
	}
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) { return win.Process{}, false, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	f := &nextBootFake{}
	m.ADB.Exec = f.exec
	result, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupAdopted, "", time.Time{}, "", "", &progressor{})
	if err != nil || result.nextRestart {
		t.Fatalf("%+v, %v", result, err)
	}
	if state, _ := readAppRoot(inst); state != appRootPending {
		t.Fatalf("state = %q, want the pending record kept", state)
	}
	if f.count(managerPackage) != 0 || f.count(".allowlist") != 0 {
		t.Fatalf("app root touched without a process: %q", f.cmds)
	}
}

// A next_app_root value that was not understood is not a choice of "off": the boot keeps the recorded app root
// state instead of revoking grants and restarting on the fallback (instsettings.Settings.Invalid).
func TestAfterBootNextInvalidAppRootKeepsState(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warnings []string
	m := New(r, logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	}))
	noQemuProcesses(t)
	fakeNextQemu(t)
	fastDebloatWait(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if err := m.writeInitMeta(inst.Index, true, "pixel", "", false, "", nil); err != nil {
		t.Fatal(err)
	}
	m.recordNextDebloatVersion(inst.Index)
	if err := markAppRoot(inst, appRootActive); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, instsettings.Path(inst.Dir), "[guest]\nnext_app_root = \"yes\"\n")
	f := &nextBootFake{}
	m.ADB.Exec = f.exec
	settings, _ := instsettings.Load(inst.Dir, nil)
	if !settings.Invalid(instsettings.KeyNextAppRoot) {
		t.Fatal("the test file's value is not invalid")
	}
	result, err := m.afterBoot(t.Context(), inst, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
	if err != nil || result.nextRestart {
		t.Fatalf("%+v, %v", result, err)
	}
	kept := false
	for _, w := range warnings {
		kept = kept || strings.Contains(w, "应用 root 设置这次不动")
	}
	if !kept {
		t.Fatalf("the invalid-value branch was not reached: %q", warnings)
	}
	if state, _ := readAppRoot(inst); state != appRootActive {
		t.Fatalf("state = %q, want the active record kept", state)
	}
	if f.count(managerPackage) != 0 || f.count(".allowlist") != 0 {
		t.Fatalf("app root touched on an invalid value: %q", f.cmds)
	}
}

// An active hook needs no printk command over ADB. A staged update, late hook
// or failed read uses the old best-effort command, not another installation.
func TestAfterBootNextConsole(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fakeNextQemu(t)
	fastDebloatWait(t)
	for _, tc := range []struct {
		name, level string
		mode        bootSetup
		wantWrites  int
	}{
		{"first setup", "3", setupLaunched, 0},
		{"normal", "3", setupLaunched, 0},
		{"adopt", "3", setupAdopted, 0},
		{"guest reboot", "3", setupNextRebooted, 0},
		{"not quiet", "7", setupLaunched, 1},
		{"unreadable", "", setupAdopted, 1},
		{"write failed", "4", setupNextRebooted, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &nextBootFake{}
			if tc.name == "write failed" {
				f.fail = []string{nextKernelConsoleQuiet}
			}
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				if strings.HasSuffix(strings.Join(args, " "), nextProbe) && tc.level != "" {
					fmt.Fprintln(out, "printk="+tc.level)
				}
				return f.exec(ctx, args, out, stderr)
			}
			got, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), tc.mode, "", time.Time{}, "", "", &progressor{})
			if err != nil || got.nextRestart || f.countExact(nextProbe) != 1 || f.count("MODAVD_MODULE_INSTALLED") != 0 ||
				f.countExact(nextKernelConsoleQuiet) != tc.wantWrites {
				t.Fatalf("boot = %+v, error = %v, commands = %q", got, err, f.cmds)
			}
		})
	}
}

// A failed optional upgrade of the released module must not bypass the
// normal zygote check or the one-shot printk fallback for this boot.
func TestAfterBootNextModuleUpgrade(t *testing.T) {
	fakeNextQemu(t)
	noQemuProcesses(t)
	fastDebloatWait(t)
	orig := guestpatch.SHA256Hex([]byte("stock"))
	fix := guestpatch.SHA256Hex([]byte(fakeAliasData))
	for _, tc := range []struct {
		name, version, actual, fail string
		deferUpgrade                bool
	}{
		{"mkdir", "1", fix, "mkdir -m 700 ", true},
		{"push", "1", fix, "/modavd.zip", true},
		{"balloon", "8", fix, "/modavd.zip", true},
		{"balloon off", "8", fix, "", false},
		{"cancel", "1", fix, "/modavd.zip", false},
		{"no module", "", "", "/modavd.zip", false},
		{"invalid version", "bad", fix, "/modavd.zip", false},
		{"future version", "99", fix, "/modavd.zip", false},
		{"missing alias", "1", "", "/modavd.zip", false},
		{"damaged alias", "1", orig, "/modavd.zip", false},
		{"install started", "1", fix, "ksud module install", false},
		{"missing reply", "1", fix, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			warnings := 0
			m := New(r, logx.New(func(level logx.Level, msg string) {
				if level == logx.Warn && strings.Contains(msg, "模块更新暂存失败") {
					warnings++
				}
			}))
			in := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := &nextBootFake{}
			if tc.name == "balloon" || tc.name == "balloon off" {
				markNextBalloonSupported(t, m)
			}
			if tc.fail != "" {
				f.fail = []string{tc.fail}
			}
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				cmd := strings.Join(args, " ")
				switch {
				case strings.HasSuffix(cmd, nextProbe):
					fmt.Fprintln(out, "installed\nprintk=7")
					if tc.name == "balloon" || tc.name == "balloon off" {
						fakeModuleProbe(out, orig, fix, tc.version)
					} else if tc.version != "" {
						fmt.Fprintf(out, "versionCode=%s\noriginal=%s\nalias=%s\n%s  linker64.alias\n", tc.version, orig, fix, tc.actual)
					}
					return 0
				case tc.version == "" && strings.HasSuffix(cmd, linkerStateScript):
					fmt.Fprintln(out, "orig="+orig)
					return 0
				case tc.name == "cancel" && strings.Contains(cmd, " push "):
					cancel()
				case tc.name == "missing reply" && strings.Contains(cmd, "ksud module install"):
					// The install command exits 0 but its completion marker never arrives.
					// nextBootFake answers the marker for a normal install, so drop its output.
					return f.exec(ctx, args, io.Discard, stderr)
				}
				return f.exec(ctx, args, out, stderr)
			}
			settings := instsettings.Defaults()
			if tc.name == "balloon off" {
				settings.NextBalloon = "off"
			}
			got, err := m.afterBoot(ctx, in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
			if tc.name == "balloon off" {
				// A supported QEMU alone must not replace a healthy v8 module when
				// this boot carries no balloon device: nothing is sent, so nothing
				// is left to fail the boot.
				if err != nil || got.nextRestart || warnings != 0 || f.count("/modavd.zip") != 0 || f.count("ksud module install") != 0 {
					t.Fatalf("balloon off still upgraded the module: %+v, %v, warnings=%d, %q", got, err, warnings, f.cmds)
				}
				return
			}
			if tc.fail != "" && f.count(tc.fail) != 1 {
				t.Fatalf("did not exercise %q: %v, %q", tc.fail, err, f.cmds)
			}
			if tc.name == "missing reply" && f.count("ksud module install") != 1 {
				t.Fatalf("did not send the install: %v, %q", err, f.cmds)
			}
			if tc.deferUpgrade {
				if err != nil || got.nextRestart || !m.initialized(in.Index) || warnings != 1 ||
					f.count("ksud module install") != 0 || f.count("sha256sum /proc/$1/root") != 1 ||
					f.countExact(nextKernelConsoleQuiet) != 1 {
					t.Fatalf("upgrade fallback: %+v, %v, warnings=%d, %q", got, err, warnings, f.cmds)
				}
				return
			}
			if err == nil || warnings != 0 || f.countExact(nextKernelConsoleQuiet) != 0 ||
				(tc.name == "cancel") != (errs.CodeOf(err) == errs.Canceled) {
				t.Fatalf("expected strict failure, got %v, warnings=%d, %q", err, warnings, f.cmds)
			}
		})
	}
}

// The first setup of a new instance leaves the automatic trim out: its disk has
// nothing to reclaim, and create's final check shares that boot's deadline. A
// later boot trims as before, and a boot of a create that was set up already
// trims nothing either, including after a KernelSU restart.
func TestAfterBootNextAutoTrimSkipsFirstSetupAndCreate(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	fakeNextQemu(t)
	fastDebloatWait(t)
	f := &nextBootFake{discard: 4096}
	slow := make(chan struct{})
	m.ADB.Exec = func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
		if strings.Contains(strings.Join(args, " "), "sm idle-maint run") {
			// A trim that always outlasts the boot's deadline, until slow is closed.
			select {
			case <-slow:
			case <-ctx.Done():
			}
		}
		return f.exec(ctx, args, stdout, stderr)
	}
	run := func(ctx context.Context) {
		t.Helper()
		if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatal(err)
		}
	}

	// The first setup does not even try: a trim here would run into the deadline.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	began := time.Now()
	run(ctx)
	if f.count(nextDiscardProbe) != 0 || f.count("sm idle-maint run") != 0 {
		t.Fatalf("first setup attempted trim: %q", f.cmds)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Fatalf("the first setup took %v: it waited for the trim", took)
	}

	// The next boot of the initialized instance trims.
	close(slow)
	run(t.Context())
	if n := f.count("sm idle-maint run"); n != 1 {
		t.Fatalf("the second boot trimmed %d times, want 1", n)
	}

	// A create's boot trims nothing, even after the first setup: the whole
	// create runs under one deadline.
	if err := m.writeDiskTrimAt(t.Context(), i, time.Now().Add(-autoTrimInterval).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := m.setCreation(i, creationCreating, "", ""); err != nil {
		t.Fatal(err)
	}
	run(t.Context())
	if f.count(nextDiscardProbe) != 1 || f.count("sm idle-maint run") != 1 {
		t.Fatalf("create attempted another trim: %q", f.cmds)
	}
	if err := m.setCreation(i, "", "", ""); err != nil {
		t.Fatal(err)
	}
	run(t.Context())
	if n := f.count("sm idle-maint run"); n != 2 {
		t.Fatalf("a normal boot after create did not trim (total %d)", n)
	}
}

// TestAfterBootNextDownloadDisk: the download disk is set up after the new engine's boot
// setup, also on a first boot whose automatic trim is skipped, but only on a rooted boot
// that completed: without root (KernelSU off) the script's `su 0` cannot run, and a boot
// that asks for a KernelSU restart tunes after the restart. download_disk = false still
// runs the script, with `off`, to remove the disks of an earlier boot. A create's boot
// does neither: the instance is shut down right after its setup.
func TestAfterBootNextDownloadDisk(t *testing.T) {
	for _, tc := range []struct {
		name     string
		noRoot   bool
		restart  bool
		enabled  bool
		creating bool
		daemon   int
		off      int
	}{
		{"rooted", false, false, true, false, 1, 0},
		{"no root", true, false, true, false, 0, 0},
		{"KernelSU restart", false, true, true, false, 0, 0},
		{"turned off", false, false, false, false, 0, 1},
		{"create's boot", false, false, true, true, 0, 0},
		{"create's boot, turned off", false, false, false, true, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			fastDebloatWait(t)
			f := &nextBootFake{ksuRestart: tc.restart}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			s := instsettings.Defaults()
			s.DownloadDisk = tc.enabled
			if tc.noRoot {
				s.NextKernelSU = "off"
			}
			if tc.creating {
				if err := m.setCreation(i, creationCreating, "", ""); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := m.afterBoot(t.Context(), inst, s, setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			if got := f.count("modavd-dldisk.sh daemon"); got != tc.daemon {
				t.Errorf("daemon ran %d times, want %d: %q", got, tc.daemon, f.cmds)
			}
			if got := f.count("modavd-dldisk.sh off"); got != tc.off {
				t.Errorf("off ran %d times, want %d: %q", got, tc.off, f.cmds)
			}
			// The first setup's trim is skipped; the download disk is not behind that check.
			if tc.daemon == 1 && f.count(nextDiscardProbe) != 0 {
				t.Errorf("the first setup probed for a trim: %q", f.cmds)
			}
		})
	}
}

// A cancel during the download disk step ends the start: the step is optional, but its cancellation is the
// caller's, and the boot must not go on as if it were complete.
func TestAfterBootNextDownloadDiskCancel(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fastDebloatWait(t)
	f := &nextBootFake{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.ADB.Exec = func(c context.Context, args []string, stdout, stderr io.Writer) int {
		if strings.Contains(strings.Join(args, " "), "modavd-dldisk.sh daemon") {
			cancel()
		}
		return f.exec(c, args, stdout, stderr)
	}
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("cancel in the download disk step: err = %v, want Canceled", err)
	}
}

// A download disk the script could not turn off (exit 1: an unreadable image, a kept disk) is a warning.
func TestAfterBootNextDownloadDiskOffFailure(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warns []string
	m := New(r, logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warns = append(warns, msg)
		}
	}))
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fastDebloatWait(t)
	f := &nextBootFake{fail: []string{"modavd-dldisk.sh off"}}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	s := instsettings.Defaults()
	s.DownloadDisk = false
	if _, err := m.afterBoot(t.Context(), inst, s, setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	for _, w := range warns {
		if strings.Contains(w, "关闭没做完") {
			return
		}
	}
	t.Errorf("no warning that the download disk was not turned off: %q", warns)
}

// TestAfterBootNextResWatch: the resource file watch runs after the new engine's boot setup like
// the download disk: on a rooted boot that completed and is not a create's. Without root (KernelSU
// off) the script's `su 0` cannot run, a boot that asks for a KernelSU restart tunes after the
// restart, and a create's boot is shut down right after its setup. resource_watch = false still
// runs the script, with `off`, to stop the watchers of an earlier boot.
func TestAfterBootNextResWatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		noRoot   bool
		enabled  bool
		creating bool
		daemon   int
		off      int
	}{
		{"rooted", false, true, false, 1, 0},
		{"no root", true, true, false, 0, 0},
		{"turned off", false, false, false, 0, 1},
		{"create's boot", false, true, true, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			fastDebloatWait(t)
			f := &nextBootFake{}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			s := instsettings.Defaults()
			s.ResourceWatch = tc.enabled
			if tc.noRoot {
				s.NextKernelSU = "off"
			}
			if tc.creating {
				if err := m.setCreation(i, creationCreating, "", ""); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := m.afterBoot(t.Context(), inst, s, setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			if got := f.count("modavd-reswatch.sh daemon"); got != tc.daemon {
				t.Errorf("daemon ran %d times, want %d: %q", got, tc.daemon, f.cmds)
			}
			if got := f.count("modavd-reswatch.sh off"); got != tc.off {
				t.Errorf("off ran %d times, want %d: %q", got, tc.off, f.cmds)
			}
			// After the download disk, as 12a after 12 on classic.
			if tc.daemon == 1 {
				disk, watch := f.index("modavd-dldisk.sh daemon"), f.index("modavd-reswatch.sh daemon")
				if disk < 0 || watch < disk {
					t.Errorf("resource watch not after the download disk (disk %d, watch %d): %q", disk, watch, f.cmds)
				}
			}
		})
	}
}

// A cancel during the resource watch step ends the start, as in the download disk step: the step is
// optional, but its cancellation is the caller's.
func TestAfterBootNextResWatchCancel(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	fastDebloatWait(t)
	f := &nextBootFake{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.ADB.Exec = func(c context.Context, args []string, stdout, stderr io.Writer) int {
		if strings.Contains(strings.Join(args, " "), "modavd-reswatch.sh daemon") {
			cancel()
		}
		return f.exec(c, args, stdout, stderr)
	}
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("cancel in the resource watch step: err = %v, want Canceled", err)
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
	// disabled tracks the packages `pm disable-user` turned off, for the debloat step's verification read.
	disabled []string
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
		case cmd == nextProbe:
			fakeModuleProbe(stdout, guestpatch.SHA256Hex(f.orig), f.fix, fmt.Sprint(nextModuleVersion))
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
		case cmd == "pm list packages --user 0":
			// A ready package list: the debloat step waits for two identical complete reads.
			fmt.Fprintln(stdout, "package:"+settingsPackage)
			for k := 0; k < nextDebloatListMinLines; k++ {
				fmt.Fprintf(stdout, "package:com.modavd.filler%03d\n", k)
			}
		case cmd == "pm list packages -d --user 0":
			for _, pkg := range f.disabled {
				fmt.Fprintln(stdout, "package:"+pkg)
			}
		case strings.HasPrefix(cmd, "pm disable-user --user 0 "):
			pkg := strings.TrimPrefix(cmd, "pm disable-user --user 0 ")
			if !slices.Contains(f.disabled, pkg) {
				f.disabled = append(f.disabled, pkg)
			}
			fmt.Fprintf(stdout, "Package: %s new state: disabled-user\n", pkg)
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
	fastDebloatWait(t)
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

// nextBootFake answers the guest commands of a new engine after-boot run and records them.
type nextBootFake struct {
	discard  int64 // advertised discard limit for /data
	cmds     []string
	packages []string // installed packages, for `pm list packages`
	// disabled are the packages the guest reports as disabled, for `pm list packages -d`.
	disabled []string
	fail     []string // a command containing one of these exits 1
	// ksuRestart: the module probe reports an installed module without a versionCode, so
	// the boot installs it again and asks for a KernelSU restart instead of tuning.
	ksuRestart bool
	// listShort: the first this many full-list reads answer a short list (a boot that just finished: pm exits 0
	// while the list has not arrived). servedShort counts the short answers that were given.
	listShort   int
	servedShort int
	// listFail makes the full-list reads exit 1.
	listFail bool
	// listCalls counts the full-list reads answered so far.
	listCalls int
	// attempts counts the `pm disable-user` commands per package.
	attempts map[string]int
	// disableAttempt, when set, is asked about each `pm disable-user --user 0 <pkg>`: ok=false makes the
	// command fail (exit 1) with the returned output; effect=false makes a successful command leave the
	// package enabled (the guest said disabled-user but did not do it). n is the package's attempt number
	// (1 for the first). Without it every command succeeds and takes effect.
	disableAttempt func(pkg string, n int) (ok, effect bool, out string)
	regionalID     string // the language request the regional helper acknowledges
	home           string // the current HOME component; empty means the list launcher
	// gles is the renderer string `dumpsys SurfaceFlinger` answers; empty answers the NVIDIA one.
	gles       string
	ime        hostImeProbe
	onImeProbe func() // called when the host IME probe runs
}

// fullPackageList is what a complete `pm list packages --user 0` answers: Settings plus the fake's packages and
// filler names, over the readiness threshold.
func (f *nextBootFake) fullPackageList() []string {
	list := []string{settingsPackage}
	list = append(list, f.packages...)
	for len(list) <= nextDebloatListMinLines {
		list = append(list, fmt.Sprintf("com.modavd.filler%03d", len(list)))
	}
	return list
}

func (f *nextBootFake) count(sub string) int {
	n := 0
	for _, c := range f.cmds {
		if strings.Contains(c, sub) {
			n++
		}
	}
	return n
}

// countExact is how many recorded commands are exactly cmd.
func (f *nextBootFake) countExact(cmd string) int {
	n := 0
	for _, c := range f.cmds {
		if c == cmd {
			n++
		}
	}
	return n
}

func (f *nextBootFake) index(sub string) int {
	for k, c := range f.cmds {
		if strings.Contains(c, sub) {
			return k
		}
	}
	return -1
}

func (f *nextBootFake) exec(_ context.Context, args []string, stdout, _ io.Writer) int {
	// The hook gets the whole adb command line: drop the private server and serial, and the leading "shell"
	// of guest commands, so the recorded command is what the guest runs.
	rest := args
	for len(rest) >= 2 && (rest[0] == "-P" || rest[0] == "-s") {
		rest = rest[2:]
	}
	if len(rest) > 0 && rest[0] == "shell" {
		rest = rest[1:]
	}
	cmd := strings.Join(rest, " ")
	f.cmds = append(f.cmds, cmd)
	for _, bad := range f.fail {
		if strings.Contains(cmd, bad) {
			return 1
		}
	}
	switch {
	case cmd == "su 0 sh -c '"+nextDiscardProbe+"'":
		fmt.Fprintln(stdout, f.discard)
	case cmd == "su 0 sh -c '"+nextDataMount+nextDataSizeRead+"'":
		fmt.Fprintln(stdout, "dev: /dev/block/dm-8\ndevice: 274877906944\nBlock count: 67108864\nBlock size: 4096\nstatfs: 4096 66000000 65000000")
	case cmd == nextProbe:
		version := fmt.Sprint(nextModuleVersion)
		if f.ksuRestart {
			version = ""
		}
		fakeModuleProbe(stdout, guestpatch.SHA256Hex([]byte("stock")), guestpatch.SHA256Hex([]byte(fakeAliasData)), version)
	case strings.Contains(cmd, "MODAVD_MODULE_INSTALLED"):
		fmt.Fprintln(stdout, "MODAVD_MODULE_INSTALLED")
	case strings.Contains(cmd, "modavd-dldisk.sh daemon"):
		fmt.Fprintf(stdout, "modavd-dldisk: started\n%s\nwatchers: 4321\n", statusMarker)
	case strings.Contains(cmd, "modavd-dldisk.sh off"):
		fmt.Fprintln(stdout, "modavd-dldisk: stopped")
	case strings.Contains(cmd, "modavd-reswatch.sh daemon"):
		fmt.Fprintf(stdout, "modavd-reswatch: started\n%s\nwatchers: 4321\nerrwatch: 1234\n", statusMarker)
	case strings.Contains(cmd, "modavd-reswatch.sh off"):
		fmt.Fprintln(stdout, "modavd-reswatch: stopped")
	case cmd == linkerStateScript:
		fmt.Fprintln(stdout, "orig="+guestpatch.SHA256Hex([]byte(fakeAliasData)))
	case strings.Contains(cmd, "sha256sum /proc/$1/root"):
		fmt.Fprintln(stdout, guestpatch.SHA256Hex([]byte(fakeAliasData)))
	case cmd == hostImeProbeScript:
		if f.onImeProbe != nil {
			f.onImeProbe()
		}
		if f.ime.Installed > 0 {
			fmt.Fprintf(stdout, "package:%s versionCode:%d\n", hostImePackage, f.ime.Installed)
		}
		fmt.Fprintf(stdout, "pm_ok\ndef=%s\nmark=%s\nsha=%s\n", f.ime.Default, flag01(f.ime.Marked), f.ime.SHA)
	case cmd == hostImeWaitScript:
		fmt.Fprintln(stdout, "ok")
	case strings.HasSuffix(cmd, hostImeReadDefault):
		if strings.Contains(cmd, "ime set "+hostImeID) {
			f.ime.Default = hostImeID
		}
		fmt.Fprintln(stdout, "def="+f.ime.Default)
	case strings.HasPrefix(cmd, "install -r "):
		fmt.Fprintln(stdout, "Success")
	case cmd == "pm list packages --user 0":
		f.listCalls++
		if f.listFail {
			fmt.Fprintln(stdout, "error: device not ready")
			return 1
		}
		if f.listCalls <= f.listShort {
			fmt.Fprintln(stdout, "package:com.android.contacts")
			fmt.Fprintln(stdout, "package:com.android.shell")
			f.servedShort++
			break
		}
		for _, pkg := range f.fullPackageList() {
			fmt.Fprintln(stdout, "package:"+pkg)
		}
	case cmd == "pm list packages -d --user 0":
		for _, pkg := range f.disabled {
			fmt.Fprintln(stdout, "package:"+pkg)
		}
	case strings.HasPrefix(cmd, "pm disable-user --user 0 "):
		pkg := strings.TrimPrefix(cmd, "pm disable-user --user 0 ")
		if f.attempts == nil {
			f.attempts = map[string]int{}
		}
		f.attempts[pkg]++
		ok, effect, out := true, true, ""
		if f.disableAttempt != nil {
			ok, effect, out = f.disableAttempt(pkg, f.attempts[pkg])
		}
		if !ok {
			fmt.Fprintln(stdout, out)
			return 1
		}
		if effect && !slices.Contains(f.disabled, pkg) {
			f.disabled = append(f.disabled, pkg)
		}
		fmt.Fprintf(stdout, "Package: %s new state: disabled-user\n", pkg)
	case strings.Contains(cmd, "pm list packages"):
		if strings.Contains(cmd, "--show-versioncode") {
			fmt.Fprintf(stdout, "package:%s versionCode:%d\n", lightLauncherPackage, root.LauncherVersionCode)
			break
		}
		listed := f.packages
		if at := strings.Index(cmd, "--user 0 "); at >= 0 {
			if filter := strings.TrimSpace(cmd[at+len("--user 0 "):]); filter != "" {
				listed = nil
				for _, pkg := range f.packages {
					if pkg == filter {
						listed = append(listed, pkg)
					}
				}
			}
		}
		for _, pkg := range listed {
			fmt.Fprintln(stdout, "package:"+pkg)
		}
	case strings.Contains(cmd, "set-home-activity"):
		f.home = lightLauncherHome
	case strings.Contains(cmd, "resolve-activity"):
		fmt.Fprintln(stdout, "priority=0")
		home := f.home
		if home == "" {
			home = lightLauncherHome
		}
		fmt.Fprintln(stdout, home)
	case strings.Contains(cmd, "pm uninstall --user 0"):
		fmt.Fprintln(stdout, "SAVED")
	case strings.Contains(cmd, "dumpsys SurfaceFlinger"):
		gles := f.gles
		if gles == "" {
			gles = "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0"
		}
		fmt.Fprintln(stdout, gles)
	case strings.Contains(cmd, "dumpsys window displays"):
		fmt.Fprintln(stdout, "mDisplayRotation=ROTATION_0")
	case strings.Contains(cmd, "org.modavd.regional.Regional"):
		fmt.Fprintf(stdout, "applied=%s\nlanguage=zh-CN\ntime_zone=Asia/Shanghai\n", f.regionalID)
	}
	return 0
}

// fastDebloatWait shortens the debloat package-list wait of a test (restored at cleanup), as this package's
// other boot waits are shortened in its tests (bootwatch_test.go, bootready_test.go).
func fastDebloatWait(t *testing.T) {
	t.Helper()
	savedInterval, savedTimeout := nextDebloatListInterval, nextDebloatListTimeout
	nextDebloatListInterval, nextDebloatListTimeout = 5*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { nextDebloatListInterval, nextDebloatListTimeout = savedInterval, savedTimeout })
}

// Model a normal Play boot with an installed module and a verified host cache.
const fakeAliasData = "test alias"

func fakeInstalledPlayModule(t *testing.T, m *Manager, inst *avd.Instance) {
	t.Helper()
	fx := m.linkerIO(t.Context(), inst)
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("stock")), FixSHA256: guestpatch.SHA256Hex([]byte(fakeAliasData))}
	writeTestFile(t, playAliasCache(fx.cache, rec.OrigSHA256), fakeAliasData)
	if err := writeLinkerAliasRecord(fx.record, rec); err != nil {
		t.Fatal(err)
	}
}

func fakeModuleProbe(out io.Writer, orig, fix, version string) {
	fmt.Fprintf(out, "installed\noriginal=%s\nalias=%s\nversionCode=%s\n%s  linker64.alias\n", orig, fix, version, fix)
	fmt.Fprintln(out, guestpatch.SHA256Hex([]byte(nextBootCompleted))+"  boot-completed.sh")
}

// nextBootInstance creates the API 37 Play image used by the setup tests.
func nextBootInstance(t *testing.T, m *Manager, req CreateRequest) *avd.Instance {
	t.Helper()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, m.Root, spec)
	i := 6
	req.Engine, req.Index, req.filesOnly = engine.Next, &i, true
	if _, err := m.Create(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	fakeInstalledPlayModule(t, m, inst)
	return inst
}

// writeNextLauncherAPK puts the list launcher's APK where the setup expects it.
func writeNextLauncherAPK(t *testing.T, m *Manager) {
	t.Helper()
	if err := os.MkdirAll(m.Root.ComponentsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.Root.LauncherAPK(), []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeRegionalReceipts writes the launch receipts the after-boot regional steps consume.
func writeRegionalReceipts(t *testing.T, m *Manager, i int) {
	t.Helper()
	s, err := m.readRegional(i)
	if err != nil || s == nil {
		t.Fatalf("regional settings: %+v, %v", s, err)
	}
	if s.LocaleRequest != nil {
		if err := os.WriteFile(m.localeBootPath(i), []byte(s.LocaleRequest.ID), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if s.TimeZoneRequest != "" {
		if err := os.WriteFile(m.zoneBootPath(i), []byte(s.TimeZoneRequest), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// fakeNextQemu makes afterBoot find a running qemu.
func fakeNextQemu(t *testing.T) {
	t.Helper()
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (win.Process, bool, error) {
		return win.Process{PID: 4242, Created: 1234}, true, nil
	}
	t.Cleanup(func() { afterBootFindQemu = saved })
}

func TestAfterBootNextHostIme(t *testing.T) {
	fakeNextQemu(t)
	fastDebloatWait(t)
	for _, tc := range []struct {
		name        string
		mode        bootSetup
		initialized bool
		apk         uint32
		guest       hostImeProbe
		fail        bool
		wantDefault string
	}{
		{"first boot", setupLaunched, false, 4901, hostImeProbe{Default: gboard}, false, hostImeID},
		{"catch up", setupLaunched, true, 4902, hostImeProbe{}, false, hostImeID},
		{"old APK", setupLaunched, false, 4900, hostImeProbe{Default: gboard}, false, gboard},
		{"missing APK", setupLaunched, false, 0, hostImeProbe{}, false, ""},
		{"user keyboard", setupLaunched, false, 4901, hostImeProbe{Default: sogouIME}, false, sogouIME},
		{"install fails", setupLaunched, false, 4901, hostImeProbe{Default: gboard}, true, gboard},
		{"upgrade fails", setupLaunched, true, 4901, hostImeProbe{Installed: 4900, Default: aospIME}, true, aospIME},
		{"take over", setupAdopted, true, 4901, hostImeProbe{Default: gboard}, false, hostImeID},
		{"take over unchanged", setupAdopted, true, 4901, hostImeProbe{Installed: 4901, Default: hostImeID, Marked: true}, false, hostImeID},
		{"upgrade after user choice", setupNextRebooted, true, 4901, hostImeProbe{Installed: 4900, Default: gboard, Marked: true}, false, gboard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var logs []logLine
			m := New(r, logx.New(func(level logx.Level, msg string) {
				if strings.Contains(msg, "宿主输入法") {
					logs = append(logs, logLine{level, msg})
				}
			}))
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			if tc.initialized {
				if err := m.writeInitMeta(inst.Index, true, "pixel", "", false, "host", nil); err != nil {
					t.Fatal(err)
				}
				m.recordNextDebloatVersion(inst.Index)
			}
			if tc.apk != 0 {
				writeMinimalAPK(t, r.ImeAPK(), hostImePackage, tc.apk)
			}
			f := &nextBootFake{ime: tc.guest}
			install := "install -r " + r.ImeAPK()
			if tc.fail {
				f.fail = []string{install}
			}
			m.ADB.Exec = f.exec
			// The IME is optional: it runs only after the first-boot record is written,
			// so a slow install cannot use up a create's time budget before it.
			probed, initializedAtProbe := false, false
			f.onImeProbe = func() { probed, initializedAtProbe = true, m.initialized(inst.Index) }
			prog := &progressor{}
			ready := false
			if tc.mode == setupAdopted {
				prog.lazyReady = func() *readyTracker { ready = true; return nil }
			}
			got, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), tc.mode, "", time.Time{}, "", "", prog)
			if err != nil || got.FirstBoot == tc.initialized || !m.initialized(inst.Index) {
				t.Fatalf("boot = %+v, %v, meta = %v", got, err, r.InstanceMeta(inst.Index))
			}
			if probed && !initializedAtProbe {
				t.Errorf("host IME probed before the first-boot record was written: %q", f.cmds)
			}
			if tc.initialized && (f.count("svc bluetooth disable") != 0 || f.listCalls != 0) {
				t.Errorf("repeated first boot: %q", f.cmds)
			}
			if f.ime.Default != tc.wantDefault || got.HostIME != (tc.wantDefault == hostImeID) {
				t.Errorf("default = %q, HostIME = %v, want %q", f.ime.Default, got.HostIME, tc.wantDefault)
			}
			if tc.apk < 4901 {
				if f.countExact(install) != 0 || f.count(hostImePackage) != 0 {
					t.Errorf("touched guest IME: %q", f.cmds)
				}
				if tc.apk == 0 && len(logs) != 0 {
					t.Errorf("missing APK should be silent: %v", logs)
				}
				if tc.apk != 0 && (len(logs) != 1 || !strings.Contains(logs[0].msg, "4900") || !strings.Contains(logs[0].msg, "4901")) {
					t.Errorf("skip log = %v", logs)
				}
				return
			}
			wantInstall := tc.guest.Installed < int64(tc.apk)
			if f.countExact(hostImeProbeScript) != 1 || f.countExact(install) != boolInt(wantInstall) {
				t.Fatalf("expected one probe, install=%v: %q", wantInstall, f.cmds)
			}
			if tc.mode == setupAdopted && ready != wantInstall {
				t.Errorf("take-over started ready tracking = %v, want %v", ready, wantInstall)
			}
			if tc.fail && (len(logs) != 1 || logs[0].level != logx.Warn || !strings.Contains(logs[0].msg, "安装失败")) {
				t.Errorf("install warning = %v", logs)
			}
			if f.count("ime enable "+hostImeID) != boolInt(!tc.fail && tc.guest.Installed == 0) ||
				f.count("ime set "+hostImeID) != boolInt(tc.wantDefault != tc.guest.Default) ||
				f.count("touch "+hostImeMarker) != boolInt(!tc.fail && !tc.guest.Marked) {
				t.Errorf("unexpected IME selection: %q", f.cmds)
			}
		})
	}
}

// TestAfterBootNextAllowInstallSources (ModAVD/ModAVD#660): every completed boot of a next instance runs the
// install-sources step, the first boot, a normal boot and a boot without root (KernelSU off) alike, as classic
// does in 7c.
func TestAfterBootNextAllowInstallSources(t *testing.T) {
	for _, tc := range []struct {
		name        string
		initialized bool
		noRoot      bool
	}{
		{"first boot", false, false},
		{"normal boot", true, false},
		{"no root", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			if tc.initialized {
				if err := m.writeInitMeta(inst.Index, true, "pixel", "", false, "host", nil); err != nil {
					t.Fatal(err)
				}
				m.recordNextDebloatVersion(inst.Index)
			}
			fastDebloatWait(t)
			f := &nextBootFake{}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			s := instsettings.Defaults()
			if tc.noRoot {
				s.NextKernelSU = "off"
			}
			if _, err := m.afterBoot(t.Context(), inst, s, setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			if n := f.countExact(allowInstallSourcesScript); n != 1 {
				t.Errorf("the install-sources script ran %d times, want 1: %q", n, f.cmds)
			}
		})
	}
}

// A failed install-sources script is only a warning: the boot completes, as on classic.
func TestAfterBootNextAllowInstallSourcesFailure(t *testing.T) {
	r, _ := portPlanRoot(t)
	var warnings []string
	m := New(r, logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn {
			warnings = append(warnings, msg)
		}
	}))
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if err := m.writeInitMeta(inst.Index, true, "pixel", "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	m.recordNextDebloatVersion(inst.Index)
	fastDebloatWait(t)
	f := &nextBootFake{fail: []string{"appops write-settings"}}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatalf("a failed install-sources step ended the boot: %v", err)
	}
	if n := f.countExact(allowInstallSourcesScript); n != 1 {
		t.Fatalf("the install-sources script ran %d times, want 1: %q", n, f.cmds)
	}
	found := false
	for _, w := range warnings {
		found = found || strings.Contains(w, "放开「安装未知应用」没做完")
	}
	if !found {
		t.Errorf("no warning for the failed step: %q", warnings)
	}
}

// TestAfterBootNextFirstBootSteps: the first boot of a next instance disables only the preinstalled
// apps the image has, installs and selects the list launcher, removes Pixel, records the renderer,
// locks the orientation and applies the pending language and time zone, in that order. The init
// record has the classic launcher/renderer fields and no error.
func TestAfterBootNextFirstBootSteps(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("zh-CN"), TimeZone: textPtr("Asia/Shanghai")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	writeRegionalReceipts(t, m, i)
	fastDebloatWait(t)
	s, err := m.readRegional(i)
	if err != nil || s == nil || s.LocaleRequest == nil {
		t.Fatalf("language request: %+v, %v", s, err)
	}
	f := &nextBootFake{
		packages:   []string{"com.google.android.youtube", "com.google.android.apps.maps", pixelLauncherPackage},
		regionalID: s.LocaleRequest.ID,
	}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := m.Root.InstanceMeta(i)
	if meta == nil || !jsonTruthy(meta.Get("initialized")) {
		t.Fatalf("not initialized: %v", meta)
	}
	if got, _ := meta.Get("launcher").Str(); got != lightLauncherPackage {
		t.Errorf("launcher = %q", got)
	}
	if got, _ := meta.Get("renderer").Str(); !strings.Contains(got, "GLES:") {
		t.Errorf("renderer = %q", got)
	}
	if items := meta.Get("initErrors").Items(); len(items) != 0 {
		t.Errorf("initErrors = %v", items)
	}
	if s, _ := m.readRegional(i); s.LocaleRequest != nil || s.TimeZoneRequest != "" {
		t.Errorf("regional request not acknowledged: %+v", s)
	}

	order := []string{
		"svc bluetooth disable",
		"pm disable-user --user 0 com.google.android.youtube",
		"install -r ",
		"set-home-activity",
		"wm user-rotation lock",
		"org.modavd.regional.Regional",
	}
	last := -1
	for _, sub := range order {
		at := f.index(sub)
		if at < 0 {
			t.Fatalf("missing %q in %q", sub, f.cmds)
		}
		if at <= last {
			t.Fatalf("%q out of order in %q", sub, f.cmds)
		}
		last = at
	}
	if n := f.count("pm disable-user --user 0 com.google.android.googlequicksearchbox"); n != 0 {
		t.Errorf("a package the image does not have was disabled: %q", f.cmds)
	}
	if n := f.count("pm disable-user --user 0 com.google.android.apps.maps"); n != 1 {
		t.Errorf("an installed package was not disabled once: %q", f.cmds)
	}
}

// TestAfterBootNextSecondBootChecks: an initialized instance does no first-boot work again, but the
// launcher is checked and the orientation policy runs.
func TestAfterBootNextSecondBootChecks(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	if err := m.writeInitMeta(i, true, lightLauncherPackage, "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	fastDebloatWait(t)
	f := &nextBootFake{packages: []string{pixelLauncherPackage}}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	if f.count("svc bluetooth disable") != 0 || f.count("install -r ") != 0 {
		t.Errorf("the second boot repeated the first-boot setup: %q", f.cmds)
	}
	if f.count("pm list packages --user 0 "+pixelLauncherPackage) != 1 {
		t.Errorf("the launcher was not checked: %q", f.cmds)
	}
	if f.count("wm user-rotation lock") != 1 {
		t.Errorf("the orientation policy did not run: %q", f.cmds)
	}
}

// TestRecheckRenderer (ModAVD/ModAVD#612): the renderer is read again only when the boot's render setting differs
// from the one the record was made with, and the re-read updates the record. The lavapipe of the new engine's
// software rendering counts as a software implementation.
func TestRecheckRenderer(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	const nvidia = "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0"
	const lavapipe = "GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (lavapipe (Mesa 24.2)), OpenGL ES 3.2"
	if err := m.writeInitMeta(i, true, "pixel", nvidia, false, "host", nil); err != nil {
		t.Fatal(err)
	}
	f := &nextBootFake{gles: lavapipe}
	m.ADB.Exec = f.exec

	// The record was made with the setting the instance starts with: nothing is read, the record stays.
	m.recheckRenderer(ctx, inst)
	if n := f.count("dumpsys SurfaceFlinger"); n != 0 {
		t.Fatalf("the renderer was read with the setting unchanged: %d reads", n)
	}
	if got, _ := r.InstanceMeta(i).Get("renderer").Str(); got != nvidia {
		t.Errorf("renderer = %q, want %q", got, nvidia)
	}

	// The user changes config.ini's hw.gpu.mode to software and boots again: the renderer is read once more, and
	// the record follows the setting and the lavapipe it now runs.
	cfgPath := filepath.Join(inst.Dir, "config.ini")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hw.gpu.mode=host") {
		t.Fatalf("config.ini has no hw.gpu.mode=host:\n%s", data)
	}
	if err := os.WriteFile(cfgPath, []byte(strings.Replace(string(data), "hw.gpu.mode=host", "hw.gpu.mode=software", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	m.recheckRenderer(ctx, changed)
	if f.count("dumpsys SurfaceFlinger") != 1 {
		t.Fatalf("the renderer was not read again after the setting changed: %q", f.cmds)
	}
	meta := r.InstanceMeta(i)
	if got, _ := meta.Get("renderer").Str(); got != lavapipe {
		t.Errorf("renderer = %q, want %q", got, lavapipe)
	}
	if sw, _ := meta.Get("softwareRenderer").BoolVal(); !sw {
		t.Error("the lavapipe was not recorded as a software renderer")
	}
	if mode, _ := meta.Get("gpuMode").Str(); mode != "software" {
		t.Errorf("gpuMode = %q, want software", mode)
	}

	// A read that gives nothing is not a detection: the record keeps the setting and the renderer it was made
	// with, and the next boot reads again instead of trusting a guess.
	if err := os.WriteFile(cfgPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	back, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	f.fail = []string{"dumpsys SurfaceFlinger"}
	m.recheckRenderer(ctx, back)
	if f.count("dumpsys SurfaceFlinger") != 2 {
		t.Fatalf("the changed setting was not read again: %q", f.cmds)
	}
	meta = r.InstanceMeta(i)
	if got, _ := meta.Get("renderer").Str(); got != lavapipe {
		t.Errorf("a failed read overwrote the renderer: %q", got)
	}
	if mode, _ := meta.Get("gpuMode").Str(); mode != "software" {
		t.Errorf("a failed read overwrote gpuMode: %q", mode)
	}

	// The read works again: the record follows the setting and what the guest now reports.
	f.fail = nil
	f.gles = nvidia
	m.recheckRenderer(ctx, back)
	meta = r.InstanceMeta(i)
	if got, _ := meta.Get("renderer").Str(); got != nvidia {
		t.Errorf("renderer = %q, want %q", got, nvidia)
	}
	if sw, _ := meta.Get("softwareRenderer").BoolVal(); sw {
		t.Error("the NVIDIA renderer was recorded as software")
	}
	if mode, _ := meta.Get("gpuMode").Str(); mode != "host" {
		t.Errorf("gpuMode = %q, want host", mode)
	}

	// A record without a render setting (an instance initialized before it was recorded, or a first boot whose
	// read failed) is read again even when config.ini's setting looks unchanged: there is nothing to compare it with.
	if err := r.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Delete("gpuMode")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reads := f.count("dumpsys SurfaceFlinger")
	m.recheckRenderer(ctx, back)
	if f.count("dumpsys SurfaceFlinger") != reads+1 {
		t.Errorf("a record without gpuMode was not read again: %q", f.cmds)
	}
	if mode, _ := r.InstanceMeta(i).Get("gpuMode").Str(); mode != "host" {
		t.Errorf("gpuMode = %q after the re-read, want host", mode)
	}
}

// TestRecheckRendererOnlyOnLaunchedBoot (ModAVD/ModAVD#612): the renderer is read again only on a boot this start
// launched. A taken-over qemu - a guest reboot inside the same one included - may run another render setting than
// config.ini has now, so its renderer must not be recorded under the current setting; the next real launch reads it.
func TestRecheckRendererOnlyOnLaunchedBoot(t *testing.T) {
	const nvidia = "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0"
	const lavapipe = "GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (lavapipe (Mesa 24.2)), OpenGL ES 3.2"
	for _, tc := range []struct {
		name  string
		mode  bootSetup
		reads int
	}{
		{"launched", setupLaunched, 1},
		{"adopted", setupAdopted, 0},
		{"owed", setupOwed, 0},
		{"guest reboot", setupNextRebooted, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			ctx := context.Background()
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			if err := m.writeInitMeta(i, true, lightLauncherPackage, nvidia, false, "host", nil); err != nil {
				t.Fatal(err)
			}
			m.recordNextDebloatVersion(i)
			// config.ini now says software, while the qemu of every mode here was launched with host
			cfgPath := filepath.Join(inst.Dir, "config.ini")
			raw, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), "hw.gpu.mode=host") {
				t.Fatalf("config.ini has no hw.gpu.mode=host:\n%s", raw)
			}
			if err := os.WriteFile(cfgPath, []byte(strings.Replace(string(raw), "hw.gpu.mode=host", "hw.gpu.mode=software", 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			changed, err := m.instance(i)
			if err != nil {
				t.Fatal(err)
			}
			f := &nextBootFake{gles: lavapipe}
			m.ADB.Exec = f.exec
			m.afterBootNextChecks(ctx, changed, tc.mode, "", false)
			if n := f.count("dumpsys SurfaceFlinger"); n != tc.reads {
				t.Errorf("dumpsys reads = %d, want %d: %q", n, tc.reads, f.cmds)
			}
			meta := r.InstanceMeta(i)
			if tc.reads == 1 {
				if mode, _ := meta.Get("gpuMode").Str(); mode != "software" {
					t.Errorf("gpuMode = %q after the launched boot, want software", mode)
				}
			} else if mode, _ := meta.Get("gpuMode").Str(); mode != "host" {
				t.Errorf("gpuMode = %q after a taken-over boot, want the record left at host", mode)
			}
		})
	}
}

// TestAfterBootNextFirstBootEmptyRendererRetried (ModAVD/ModAVD#612): a first boot whose renderer read gives
// nothing is still a finished initialization (the probe is optional), but it records no render setting: the next
// launch with the same setting reads again, since there is no setting to match. Otherwise the same-setting
// shortcut would keep the empty record forever.
func TestAfterBootNextFirstBootEmptyRendererRetried(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	fastDebloatWait(t)
	f := &nextBootFake{fail: []string{"dumpsys SurfaceFlinger"}}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := r.InstanceMeta(i)
	if !jsonTruthy(meta.Get("initialized")) {
		t.Fatal("the failed optional renderer probe blocked the first boot")
	}
	for _, key := range []string{"renderer", "softwareRenderer", "gpuMode"} {
		if meta.Get(key) != nil {
			t.Errorf("a failed renderer read recorded %s: %v", key, meta.Get(key))
		}
	}

	// The next launch with the same setting: no setting was recorded to match, so it reads again and records both.
	f.fail = nil
	f.gles = "GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (lavapipe (Mesa 24.2)), OpenGL ES 3.2"
	next, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.afterBoot(ctx, next, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta = r.InstanceMeta(i)
	if got, _ := meta.Get("renderer").Str(); !strings.Contains(got, "lavapipe") {
		t.Errorf("renderer = %q after the retry", got)
	}
	if mode, _ := meta.Get("gpuMode").Str(); mode != next.Config.Value("hw.gpu.mode") {
		t.Errorf("gpuMode = %q, want the current setting %q", mode, next.Config.Value("hw.gpu.mode"))
	}
}

// TestAfterBootNextOldPreviewGetsLauncher: an instance initialized by the first new-engine version has no
// launcher record and still runs the stock launcher. The next launched boot installs the list launcher and
// keeps it initialized.
func TestAfterBootNextOldPreviewGetsLauncher(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	fastDebloatWait(t)
	f := &nextBootFake{packages: []string{pixelLauncherPackage}, home: pixelLauncherPackage + "/.Launcher"}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := m.Root.InstanceMeta(i)
	if !jsonTruthy(meta.Get("initialized")) {
		t.Error("the catch-up unset initialized")
	}
	if got, _ := meta.Get("launcher").Str(); got != lightLauncherPackage {
		t.Errorf("launcher = %q after the catch-up", got)
	}
	for _, sub := range []string{"install -r ", "set-home-activity", "pm uninstall --user 0 " + pixelLauncherPackage} {
		if f.count(sub) == 0 {
			t.Errorf("missing %q in %q", sub, f.cmds)
		}
	}
}

// TestAfterBootNextOldPreviewKeepsChosenHome: an old preview instance has no launcher record, but an empty
// record does not mean the user still runs the stock launcher. A HOME the user chose, or one that cannot be
// read, is kept: only the stock launcher is migrated (as classic ensureListLauncher reads HOME first).
func TestAfterBootNextOldPreviewKeepsChosenHome(t *testing.T) {
	for _, tc := range []struct {
		name string
		home string
		fail []string
	}{
		{"user selected", "com.example.other/.Home", nil},
		{"unreadable", "", []string{"resolve-activity"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			ctx := context.Background()
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			writeNextLauncherAPK(t, m)
			if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
				t.Fatal(err)
			}
			fastDebloatWait(t)
			f := &nextBootFake{packages: []string{pixelLauncherPackage}, home: tc.home, fail: tc.fail}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			for _, sub := range []string{"install -r ", "set-home-activity", "pm uninstall --user 0 "} {
				if f.count(sub) != 0 {
					t.Errorf("the kept HOME was changed (%q): %q", sub, f.cmds)
				}
			}
			if got, _ := m.Root.InstanceMeta(i).Get("launcher").Str(); got != "" {
				t.Errorf("launcher = %q after keeping the user's HOME", got)
			}
		})
	}
}

// TestAfterBootNextPixelRecordChecksHome: a first boot without the launcher APK records launcher=pixel. When the
// APK arrives with a later version, that record is no more proof than an empty one that the user still runs the
// stock launcher: a HOME the user chose (or one that cannot be read) is kept and the record stays, while the
// stock launcher is migrated as before.
func TestAfterBootNextPixelRecordChecksHome(t *testing.T) {
	for _, tc := range []struct {
		name    string
		home    string
		fail    []string
		migrate bool
	}{
		{"user selected", "com.example.other/.Home", nil, false},
		{"unreadable", "", []string{"resolve-activity"}, false},
		{"stock launcher", pixelLauncherPackage + "/.Launcher", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			ctx := context.Background()
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			writeNextLauncherAPK(t, m)
			if err := m.writeInitMeta(i, true, "pixel", "", false, "host", nil); err != nil {
				t.Fatal(err)
			}
			fastDebloatWait(t)
			f := &nextBootFake{packages: []string{pixelLauncherPackage}, home: tc.home, fail: tc.fail}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			want := "pixel"
			if tc.migrate {
				want = lightLauncherPackage
			}
			for _, sub := range []string{"install -r ", "set-home-activity", "pm uninstall --user 0 " + pixelLauncherPackage} {
				if n := f.count(sub); (n != 0) != tc.migrate {
					t.Errorf("%q ran %d times, migrate=%v: %q", sub, n, tc.migrate, f.cmds)
				}
			}
			if got, _ := m.Root.InstanceMeta(i).Get("launcher").Str(); got != want {
				t.Errorf("launcher = %q, want %q", got, want)
			}
		})
	}
}

// TestAfterBootNextFailuresDoNotStopBoot: a failed orientation and language step are recorded in
// initErrors and the boot still succeeds; the later step runs after the earlier failure.
func TestAfterBootNextFailuresDoNotStopBoot(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("zh-CN"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	writeRegionalReceipts(t, m, i)
	fastDebloatWait(t)
	s, _ := m.readRegional(i)
	f := &nextBootFake{
		packages:   []string{pixelLauncherPackage},
		fail:       []string{"wm user-rotation lock", "org.modavd.regional.Regional"},
		regionalID: s.LocaleRequest.ID,
	}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatalf("a failed step stopped the boot: %v", err)
	}
	meta := m.Root.InstanceMeta(i)
	if jsonTruthy(meta.Get("initialized")) {
		t.Error("initialized although steps failed")
	}
	errorsText := ""
	for _, v := range meta.Get("initErrors").Items() {
		s, _ := v.Str()
		errorsText += s + "\n"
	}
	if !strings.Contains(errorsText, "方向") || !strings.Contains(errorsText, "语言") {
		t.Errorf("initErrors = %q", errorsText)
	}
	if f.index("wm user-rotation lock") > f.index("org.modavd.regional.Regional") {
		t.Errorf("the language step did not run after the failed orientation: %q", f.cmds)
	}
}

// TestAfterBootNextDebloatWaitsForFullList: right after boot `pm list packages --user 0` can exit 0 while
// answering with a short list; the step waits until two reads in a row give the complete list, then disables
// every manifest package the image has — Gemini and Personal Safety among them, the two only the new engine's
// manifest carries — and records the manifest version.
func TestAfterBootNextDebloatWaitsForFullList(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := context.Background()
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	fastDebloatWait(t)
	f := &nextBootFake{
		packages:  []string{"com.google.android.youtube", "com.google.android.apps.bard", "com.google.android.apps.safetyhub"},
		listShort: 2,
	}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	meta := m.Root.InstanceMeta(i)
	if meta == nil || !jsonTruthy(meta.Get("initialized")) {
		t.Fatalf("not initialized: %v", meta)
	}
	if items := meta.Get("initErrors").Items(); len(items) != 0 {
		t.Errorf("initErrors = %v", items)
	}
	for _, pkg := range []string{"com.google.android.youtube", "com.google.android.apps.bard", "com.google.android.apps.safetyhub"} {
		if n := f.count("pm disable-user --user 0 " + pkg); n != 1 {
			t.Errorf("%s was disabled %d times, want 1: %q", pkg, n, f.cmds)
		}
	}
	if v, _ := meta.Get(nextDebloatVersionKey).Int(); v != nextDebloatVersion {
		t.Errorf("%s = %d, want %d", nextDebloatVersionKey, v, nextDebloatVersion)
	}
	// Nothing was disabled while the list was short: the short answers really happened, and the first
	// disable-user comes only after the list reads.
	if f.servedShort != 2 {
		t.Errorf("the fake served %d short lists, want 2: %q", f.servedShort, f.cmds)
	}
	reads, first := 0, -1
	for k, c := range f.cmds {
		if strings.HasPrefix(c, "pm disable-user") {
			first = k
			break
		}
		if c == "pm list packages --user 0" {
			reads++
		}
	}
	if first < 0 {
		t.Fatalf("nothing was disabled: %q", f.cmds)
	}
	if reads < 2 {
		t.Errorf("only %d package-list reads before the first disable, want the list waited for", reads)
	}
}

// TestAfterBootNextDebloatListNeverReady: a package list that never becomes complete, or whose reads always
// fail, is a failure and never "nothing to disable": the first boot records it in initErrors, leaves the
// instance uninitialized and records no manifest version, and no app is disabled.
func TestAfterBootNextDebloatListNeverReady(t *testing.T) {
	for _, tc := range []struct {
		name      string
		listShort int
		listFail  bool
	}{
		{"list never complete", 1 << 30, false},
		{"reads always fail", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			writeNextLauncherAPK(t, m)
			fastDebloatWait(t)
			f := &nextBootFake{listShort: tc.listShort, listFail: tc.listFail}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(context.Background(), inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			meta := m.Root.InstanceMeta(i)
			if jsonTruthy(meta.Get("initialized")) {
				t.Error("initialized although the package list never became ready")
			}
			errorsText := ""
			for _, v := range meta.Get("initErrors").Items() {
				s, _ := v.Str()
				errorsText += s + "\n"
			}
			if !strings.Contains(errorsText, "预装应用列表没就绪") {
				t.Errorf("initErrors = %q", errorsText)
			}
			if n := f.count("pm disable-user"); n != 0 {
				t.Errorf("apps were disabled although the list was never ready: %q", f.cmds)
			}
			if v, _ := meta.Get(nextDebloatVersionKey).Int(); v == nextDebloatVersion {
				t.Error("the manifest version was recorded although the debloat step failed")
			}
		})
	}
}

// TestAfterBootNextDebloatRetriesFailedPackages: one package's `pm disable-user` fails while another's
// succeeds. The failed one is retried on its own; it succeeds on the retry and nothing is recorded as a
// failure, or it keeps failing and is named in the failure (with the tail of its command output) while the
// other package is disabled anyway.
func TestAfterBootNextDebloatRetriesFailedPackages(t *testing.T) {
	const bad = "com.google.android.youtube"
	const good = "com.google.android.apps.bard"
	for _, tc := range []struct {
		name    string
		failAll bool
	}{
		{"succeeds on retry", false},
		{"keeps failing", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			writeNextLauncherAPK(t, m)
			fastDebloatWait(t)
			f := &nextBootFake{packages: []string{bad, good}}
			f.disableAttempt = func(pkg string, n int) (bool, bool, string) {
				if pkg == bad && (tc.failAll || n == 1) {
					return false, false, "Unknown package: " + pkg
				}
				return true, true, ""
			}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(context.Background(), inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			meta := m.Root.InstanceMeta(i)
			if n := f.attempts[good]; n != 1 {
				t.Errorf("%s was attempted %d times, want 1 (not redone once disabled): %q", good, n, f.cmds)
			}
			if !slices.Contains(f.disabled, good) {
				t.Errorf("%s was not disabled: %v", good, f.disabled)
			}
			if tc.failAll {
				if n := f.attempts[bad]; n != nextDebloatMaxRounds {
					t.Errorf("%s was attempted %d times, want the %d rounds: %q", bad, n, nextDebloatMaxRounds, f.cmds)
				}
				if jsonTruthy(meta.Get("initialized")) {
					t.Error("initialized although a package stayed enabled")
				}
				errorsText := ""
				for _, v := range meta.Get("initErrors").Items() {
					s, _ := v.Str()
					errorsText += s + "\n"
				}
				if !strings.Contains(errorsText, bad) || !strings.Contains(errorsText, "Unknown package") {
					t.Errorf("initErrors = %q, want the package and its command output", errorsText)
				}
				if v, _ := meta.Get(nextDebloatVersionKey).Int(); v == nextDebloatVersion {
					t.Error("the manifest version was recorded although the debloat step failed")
				}
				return
			}
			if n := f.attempts[bad]; n != 2 {
				t.Errorf("%s was attempted %d times, want the retry: %q", bad, n, f.cmds)
			}
			if !slices.Contains(f.disabled, bad) {
				t.Errorf("%s was not disabled after the retry: %v", bad, f.disabled)
			}
			if !jsonTruthy(meta.Get("initialized")) {
				t.Error("not initialized although the retry disabled the package")
			}
			if items := meta.Get("initErrors").Items(); len(items) != 0 {
				t.Errorf("initErrors = %v", items)
			}
			if v, _ := meta.Get(nextDebloatVersionKey).Int(); v != nextDebloatVersion {
				t.Errorf("%s = %d, want %d", nextDebloatVersionKey, v, nextDebloatVersion)
			}
		})
	}
}

// TestAfterBootNextDebloatVerifyRetries: a disable command can exit 0 and print disabled-user without the
// package being off. The verification read of the disabled list catches it and the package is retried.
func TestAfterBootNextDebloatVerifyRetries(t *testing.T) {
	const pkg = "com.google.android.youtube"
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	writeNextLauncherAPK(t, m)
	fastDebloatWait(t)
	f := &nextBootFake{packages: []string{pkg}}
	f.disableAttempt = func(p string, n int) (bool, bool, string) {
		if p == pkg && n == 1 {
			// exits 0 and prints disabled-user, but the package stays enabled
			return true, false, ""
		}
		return true, true, ""
	}
	m.ADB.Exec = f.exec
	fakeNextQemu(t)
	if _, err := m.afterBoot(context.Background(), inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
		time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	if n := f.attempts[pkg]; n != 2 {
		t.Errorf("%s was attempted %d times, want the verification's retry: %q", pkg, n, f.cmds)
	}
	if !slices.Contains(f.disabled, pkg) {
		t.Errorf("%s was not disabled: %v", pkg, f.disabled)
	}
	if n := f.count("pm list packages -d --user 0"); n < 2 {
		t.Errorf("the disabled list was read %d times, want the verification read: %q", n, f.cmds)
	}
	meta := m.Root.InstanceMeta(i)
	if !jsonTruthy(meta.Get("initialized")) {
		t.Error("not initialized although the retry disabled the package")
	}
	if items := meta.Get("initErrors").Items(); len(items) != 0 {
		t.Errorf("initErrors = %v", items)
	}
}

// TestAfterBootNextDebloatCatchUp: an initialized instance whose record has no manifest version (initialized by
// an older version) runs the disable step on its next boot and records the version; packages already disabled
// are not touched again. One whose record is already current does nothing. A failed catch-up leaves the record
// alone for the next boot and does not unset initialized. The catch-up runs the disable step and nothing else:
// no first-boot step runs with it.
func TestAfterBootNextDebloatCatchUp(t *testing.T) {
	for _, tc := range []struct {
		name       string
		recorded   int64 // the manifest version in the record; -1 means the key is absent
		failAll    bool
		wantRun    bool
		wantRecord bool
	}{
		{"missing record", -1, false, true, true},
		{"older record", 0, false, true, true},
		{"already current", nextDebloatVersion, false, false, false},
		{"catch-up fails", -1, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := inst.Index
			initial := map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}
			if tc.recorded >= 0 {
				initial[nextDebloatVersionKey] = jsonord.NewInt(tc.recorded)
			}
			if err := m.Root.UpdateInstanceMeta(i, initial); err != nil {
				t.Fatal(err)
			}
			fastDebloatWait(t)
			f := &nextBootFake{packages: []string{"com.google.android.youtube", "com.google.android.apps.bard"}}
			// The YouTube package is already disabled on the guest: it must not be touched again.
			f.disabled = []string{"com.google.android.youtube"}
			if tc.failAll {
				f.disableAttempt = func(p string, _ int) (bool, bool, string) {
					return false, false, "Unknown package: " + p
				}
			}
			m.ADB.Exec = f.exec
			fakeNextQemu(t)
			if _, err := m.afterBoot(context.Background(), inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			if tc.wantRun {
				want := 1
				if tc.failAll {
					want = nextDebloatMaxRounds // retried on its own until the rounds run out
				}
				if n := f.count("pm disable-user --user 0 com.google.android.apps.bard"); n != want {
					t.Errorf("bard was disabled %d times, want %d: %q", n, want, f.cmds)
				}
				if n := f.count("pm disable-user --user 0 com.google.android.youtube"); n != 0 {
					t.Errorf("an already-disabled package was processed again: %q", f.cmds)
				}
			} else if n := f.count("pm disable-user"); n != 0 {
				t.Errorf("the current record still ran the disable step: %q", f.cmds)
			}
			if n := f.count("svc bluetooth disable"); n != 0 {
				t.Errorf("the catch-up ran a first-boot step: %q", f.cmds)
			}
			if n := f.count("install -r "); n != 0 {
				t.Errorf("the catch-up ran a first-boot step: %q", f.cmds)
			}
			meta := m.Root.InstanceMeta(i)
			if !jsonTruthy(meta.Get("initialized")) {
				t.Error("the catch-up unset initialized")
			}
			v, ok := meta.Get(nextDebloatVersionKey).Int()
			switch {
			case tc.wantRecord:
				if !ok || v != nextDebloatVersion {
					t.Errorf("%s = %d (%v), want %d", nextDebloatVersionKey, v, ok, nextDebloatVersion)
				}
			case tc.recorded >= 0:
				if !ok || v != tc.recorded {
					t.Errorf("%s = %d (%v), want it kept at %d", nextDebloatVersionKey, v, ok, tc.recorded)
				}
			default:
				if ok {
					t.Errorf("%s was recorded although the catch-up did not finish: %d", nextDebloatVersionKey, v)
				}
			}
		})
	}
}

// TestClassicFirstBootNoNextDebloatPackages: the classic first boot disables exactly debloatPackages: the two
// packages only the new engine's manifest carries (Gemini, Personal Safety) are not among its commands.
func TestClassicFirstBootNoNextDebloatPackages(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	var commands []string
	m.ADB.Exec = func(_ context.Context, args []string, _, _ io.Writer) int {
		commands = append(commands, strings.Join(args, " "))
		return 0
	}
	m.firstBootInit(context.Background(), i)
	joined := strings.Join(commands, "\n")
	for _, pkg := range []string{"com.google.android.apps.bard", "com.google.android.apps.safetyhub"} {
		if strings.Contains(joined, pkg) {
			t.Errorf("the classic first boot disabled %s: %q", pkg, commands)
		}
	}
	if !strings.Contains(joined, "pm disable-user --user 0 com.google.android.youtube") {
		t.Errorf("the classic first boot did not disable its own list: %q", commands)
	}
}

// TestRegionalLaunchPlanNext: a next launch carries -timezone and writes the language/time-zone
// receipts the after-boot steps consume; after the zone was applied, later launches keep the
// guest's zone (KeepGuestTimeZoneEnv).
func TestRegionalLaunchPlanNext(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	m.hostTimeZone = func() (string, error) { return "Asia/Shanghai", nil }
	inst := nextBootInstance(t, m, CreateRequest{})
	i := inst.Index
	plan := func() *launchPlan {
		t.Helper()
		in, err := m.instance(i)
		if err != nil {
			t.Fatal(err)
		}
		settings := instsettings.Defaults()
		settings.NextKernelSU = "off"
		p, err := m.launchPlanFor(context.Background(), in, settings, 3072, false)
		if errs.CodeOf(err) == errs.Busy {
			t.Skipf("ports of instance %d in use on this machine: %v", i, err)
		}
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := plan()
	if !strings.Contains(" "+strings.Join(first.args, " ")+" ", " -timezone Asia/Shanghai ") {
		t.Fatalf("first launch arguments: %v", first.args)
	}
	for _, path := range []string{m.localeBootPath(i), m.zoneBootPath(i)} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("missing boot receipt %s: %v", path, err)
		}
	}
	if v, ok := lastEnv(mustEmulatorEnv(t, m, engine.Next, i, r.ShaderCacheDir(), first.env...), KeepGuestTimeZoneEnv); ok {
		t.Fatalf("the launch that sets the zone kept the guest's: %q", v)
	}
	if err := m.applyZoneOnce(i, setupLaunched); err != nil {
		t.Fatal(err)
	}
	second := plan()
	if !strings.Contains(" "+strings.Join(second.args, " ")+" ", " -timezone Asia/Shanghai ") {
		t.Fatalf("later launch arguments: %v", second.args)
	}
	if v, ok := lastEnv(mustEmulatorEnv(t, m, engine.Next, i, r.ShaderCacheDir(), second.env...), KeepGuestTimeZoneEnv); !ok || v != "1" {
		t.Fatalf("a later launch does not keep the guest's zone: %q %v", v, ok)
	}
}

// TestParseGuestRegionalUnsetValues: getprop prints "" and settings prints "null" for unset values;
// neither is a language, and an unset time zone keeps the language that was read.
func TestParseGuestRegionalUnsetValues(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		want      *RegionalGuest
	}{
		{"empty language fails", "language=\ntime_zone=Asia/Tokyo\n", nil},
		{"null language fails", "language=null\ntime_zone=Asia/Tokyo\n", nil},
		{"null time zone keeps language", "language=ja-JP\ntime_zone=null\n", &RegionalGuest{Language: "ja-JP"}},
		{"empty time zone keeps language", "language=ja-JP\ntime_zone=\n", &RegionalGuest{Language: "ja-JP"}},
		{"locale list takes the first", "language=zh-CN,en-US\ntime_zone=Asia/Shanghai\n", &RegionalGuest{Language: "zh-CN", TimeZone: "Asia/Shanghai"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, msg := parseGuestRegional(tc.out)
			if tc.want == nil {
				if got != nil || msg == "" {
					t.Fatalf("accepted as %+v (%q)", got, msg)
				}
				return
			}
			if got == nil || *got != *tc.want || msg != "" {
				t.Fatalf("got %+v (%q), want %+v", got, msg, tc.want)
			}
		})
	}
}

// TestLaunchPlanNextSavedFPS: what the emulator is given for hw.lcd.vsync (config.ini, written before the start): an
// unusable saved rate is 60, a historical 173 stays 173, and the boot does not refuse either.
func TestLaunchPlanNextSavedFPS(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.hostLanguage = func() (string, error) { return "en-US", nil }
	m.hostTimeZone = func() (string, error) { return "Asia/Shanghai", nil }
	inst := nextBootInstance(t, m, CreateRequest{})
	i := inst.Index
	path := avd.ConfigPath(r, i)
	for _, tt := range []struct{ raw, want string }{{"1001", "60"}, {"-1", "60"}, {"173", "173"}} {
		cfg, err := avd.ReadIni(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Set("hw.lcd.vsync", tt.raw)
		if err := avd.WriteIni(path, cfg); err != nil {
			t.Fatal(err)
		}
		in, err := m.instance(i)
		if err != nil {
			t.Fatal(err)
		}
		settings := instsettings.Defaults()
		settings.NextKernelSU = "off"
		if _, err := m.launchPlanFor(context.Background(), in, settings, 3072, false); errs.CodeOf(err) == errs.Busy {
			t.Skipf("ports of instance %d in use on this machine: %v", i, err)
		} else if err != nil {
			t.Fatalf("saved %q: %v", tt.raw, err)
		}
		after, err := avd.ReadIni(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := after.Value("hw.lcd.vsync"); got != tt.want {
			t.Fatalf("saved %q: the emulator gets %q, want %q", tt.raw, got, tt.want)
		}
	}
}
