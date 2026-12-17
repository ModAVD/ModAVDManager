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

	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
)

// No emulator or real adb. Use an existing Play fixture with an intact
// installed module and no eligible optional libraries.
func TestE25ModuleLifecycle(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{})
	off := noServices(t)
	on, err := (nextServices{clean: true}).payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	live := off
	var pending *nextServicePayload
	var writes, receipts int
	f := &nextBootFake{}
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(cmd, nextProbe):
			orig, fix := guestpatch.SHA256Hex([]byte("stock")), guestpatch.SHA256Hex([]byte(fakeAliasData))
			write := func(p nextServicePayload) {
				fmt.Fprintf(out, "original=%s\nalias=%s\nversionCode=%d\n%s  linker64.alias\n", orig, fix, nextModuleVersion, fix)
				for name, sum := range p.sums {
					fmt.Fprintf(out, "%s  %s\n", sum, name)
				}
			}
			fmt.Fprintln(out, "installed")
			write(live)
			if pending != nil {
				fmt.Fprintln(out, nextPendingMarker)
				write(*pending)
			}
		case strings.Contains(cmd, "ksud module install"):
			writes++
			fmt.Fprintln(out, "MODAVD_MODULE_INSTALLED")
		case strings.Contains(cmd, "service-$1.ready"):
			receipts++
			fmt.Fprintln(out, "cleanup=ready")
		case strings.Contains(cmd, "modavd-proxyd start") || strings.Contains(cmd, " daemon off"):
			t.Errorf("started a guest daemon via adb: %s", cmd)
		default:
			return f.exec(ctx, args, out, stderr)
		}
		return 0
	}
	run := func(mode bootSetup, restart bool, n int) {
		t.Helper()
		got, err := m.ensureNextKernelSU(t.Context(), inst, mode, &progressor{}, guestpatch.Options{}, true)
		// Finishing module installation is not itself a receipt check. A
		// normal launch carries the expected services to the final boot step.
		if !restart && got.services.Cleanup {
			if err := got.services.verify(m.linkerIO(t.Context(), inst).guestIO, func() { t.Error("unexpected cleanup failure") }); err != nil {
				t.Fatal(err)
			}
		}
		if err != nil || got.restart != restart || writes != n {
			t.Fatalf("boot=%+v writes=%d error=%v", got, writes, err)
		}
	}
	run(setupLaunched, false, 0)
	keep := func(value bool) {
		if err := m.Root.UpdateInstanceMeta(inst.Index, map[string]*jsonord.Value{appKeepaliveKey: jsonord.NewBool(value)}); err != nil {
			t.Fatal(err)
		}
	}
	keep(false)
	run(setupAdopted, false, 1)
	pending = &on
	run(setupAdopted, false, 1)
	run(setupLaunched, true, 1)
	live, pending = on, nil
	run(setupLaunched, false, 1)
	if receipts != 1 {
		t.Fatalf("missing live receipt: %d", receipts)
	}
	keep(true)
	run(setupLaunched, true, 2)
	live = off
	run(setupLaunched, false, 2)
}

func TestE25NextProxySave(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{})
	m.ADB.Exec = func(context.Context, []string, io.Writer, io.Writer) int {
		t.Error("Next proxy setting must not touch the running guest")
		return 1
	}
	off := false
	got, err := m.SetAppProxy(t.Context(), inst.Index, appproxy.Change{Enabled: &off})
	if err != nil || got.Applied != "next_boot" || got.Enabled {
		t.Fatalf("saved=%+v error=%v", got, err)
	}
}

func TestE25R2MalformedProxyStillBoots(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	warns := 0
	m := New(r, logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn && strings.Contains(msg, "按应用代理设置格式有误") {
			warns++
		}
	}))
	in := nextBootInstance(t, m, CreateRequest{})
	if err := m.Root.UpdateInstanceMeta(in.Index, map[string]*jsonord.Value{
		appproxy.MetaKey: jsonord.NewString("not an object"), appKeepaliveKey: jsonord.NewBool(false),
	}); err != nil {
		t.Fatal(err)
	}
	p, err := m.readNextServices(in.Index)
	if err != nil || !p.clean || len(p.proxy) != 0 || warns != 1 {
		t.Fatalf("profile=%+v err=%v warnings=%d", p, err, warns)
	}
}

func TestE25R2DiagnosticsHiddenOnRootlessBoot(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	if err := m.Root.UpdateInstanceMeta(in.Index, map[string]*jsonord.Value{"diagnostics": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	v := m.instanceInfo(t.Context(), in, nil, nil)
	if !v.Diagnostics || !v.EngineCaps.Diagnostics {
		t.Fatal("rooted diagnostics not shown")
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_kernelsu = \"off\"\n")
	v = m.instanceInfo(t.Context(), in, nil, nil)
	if v.Diagnostics || v.EngineCaps.Diagnostics || !v.EngineCaps.AppKeepalive {
		t.Fatalf("rootless diagnostics shown: %+v", v.EngineCaps)
	}
}

func TestE25R2ReceiptAtEndOfSetup(t *testing.T) {
	for _, proxy := range []bool{false, true} {
		t.Run(fmt.Sprint("proxy=", proxy), func(t *testing.T) {
			noQemuProcesses(t)
			fakeNextQemu(t)
			fastDebloatWait(t)
			r, _ := portPlanRoot(t)
			warnings := 0
			m := New(r, logx.New(func(level logx.Level, msg string) {
				if level == logx.Warn && strings.Contains(msg, "后台应用清理未就绪") {
					warnings++
				}
			}))
			in := nextBootInstance(t, m, CreateRequest{})
			writeMinimalAPK(t, r.ImeAPK(), hostImePackage, nextHostImeMinVersion)
			setting := appproxy.Setting{Enabled: proxy, Server: "http://10.0.2.2:8899", Apps: []string{"org.example.test"}}
			if err := m.Root.UpdateInstanceMeta(in.Index, map[string]*jsonord.Value{
				appKeepaliveKey: jsonord.NewBool(false), appproxy.MetaKey: settingValue(nil, setting),
			}); err != nil {
				t.Fatal(err)
			}
			load := func(string) ([]byte, error) { return []byte("mock daemon"), nil }
			old := nextDaemonBytes
			nextDaemonBytes = load
			t.Cleanup(func() { nextDaemonBytes = old })
			p, err := m.readNextServices(in.Index)
			if err != nil {
				t.Fatal(err)
			}
			payload, err := p.payload("x86_64", load)
			if err != nil {
				t.Fatal(err)
			}
			f := &nextBootFake{}
			var checked bool
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				cmd := strings.Join(args, " ")
				switch {
				case strings.HasSuffix(cmd, nextProbe):
					fmt.Fprintf(out, "installed\noriginal=%s\nalias=%s\nversionCode=%d\n%s  linker64.alias\n",
						guestpatch.SHA256Hex([]byte("stock")), guestpatch.SHA256Hex([]byte(fakeAliasData)), nextModuleVersion, guestpatch.SHA256Hex([]byte(fakeAliasData)))
					for name, sum := range payload.sums {
						fmt.Fprintf(out, "%s  %s\n", sum, name)
					}
					return 0
				case strings.Contains(cmd, "service-$1.ready"):
					checked = true
					if f.countExact(hostImeProbeScript) == 0 {
						t.Error("asked for receipts before the host IME step")
					}
					fmt.Fprintln(out, "proxy=missing\ncleanup=missing")
					return 0
				default:
					return f.exec(ctx, args, out, stderr)
				}
			}
			_, err = m.afterBoot(t.Context(), in, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{})
			if !checked || warnings != 1 || (proxy && errs.CodeOf(err) != errs.NotReady) || (!proxy && err != nil) {
				t.Fatalf("checked=%v warnings=%d error=%v", checked, warnings, err)
			}
		})
	}
}

// Full Start flow, with the test process and in-memory adb fixtures instead
// of an emulator. This is the same QEMU that a failed start leaves running.
func TestE25R3SameBootStartRetriesRequiredProxyReceipt(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	if err := m.writeInitMeta(in.Index, true, "pixel", "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	m.recordNextDebloatVersion(in.Index)
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), in.Index, r.Ports().Console(in.Index), false, "")
	writeNextRuntime(t, adb.NextDiscoveryDir(r), q.PID, fmt.Sprintf(nextRuntimeIni, r.Ports().Adb(in.Index), r.Ports().Console(in.Index), in.Dir, r.Ports().Console(in.Index)+2), time.Now())
	withVar(t, &startFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &waitBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &listQemuProcesses, func() ([]host.Process, error) { return []host.Process{q}, nil })
	withVar(t, &afterBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) { return true, true })
	bootID := testBootA
	failRead := false
	withVar(t, &guestBootRead, func(_ int, reregister bool) (bool, string, bool) {
		if failRead && reregister {
			failRead = false
			return false, "", false
		}
		return true, bootID, false
	})
	f := &nextBootFake{}
	queries := 0
	var receiptBoot string
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		if strings.Contains(cmd, "service-$1.ready") {
			queries++
			if !strings.Contains(cmd, `[ "$boot" = "`+bootID+`" ] || exit 1`) {
				t.Errorf("receipt not pinned to current boot %s", bootID)
			}
			if receiptBoot == bootID {
				fmt.Fprintln(out, "proxy=ready\ncleanup=missing")
			} else {
				fmt.Fprintln(out, "proxy=missing\ncleanup=missing")
			}
			return 0
		}
		return f.exec(ctx, args, out, stderr)
	}
	withVar(t, &startPrepareLaunch, func(*Manager, context.Context, *avd.Instance, instsettings.Settings, bool, ...string) (*launchPlan, error) {
		t.Error("adopting Start must not launch again")
		return nil, errs.New(errs.Internal, "unexpected launch")
	})
	// A temporary write failure on adoption must not eat the only copy
	// of the launch intent, even when ordinary setup has already expired.
	if err := m.writeSetupMarker(in.Index, setupMarker{QemuPID: q.PID, QemuCreated: q.Created,
		ValidUntil: time.Now().Add(-time.Hour).Unix(), NextServices: &nextServiceExpect{Proxy: true}}); err != nil {
		t.Fatal(err)
	}
	blocked := m.nextServiceBootPath(in.Index)
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(t.Context(), in.Index, StartOptions{NoBridge: true, Timeout: time.Second * 15}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("adopted without persisting the requirement: %v", err)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if mk, ok := m.readSetupMarker(in.Index); !ok || !mk.matches(q) || mk.NextServices == nil || !mk.NextServices.Proxy {
		t.Fatal("lost the only proxy intent on write failure")
	}
	// The original launch wanted a proxy, but the settings for the next
	// cold boot now say off. Re-reading metadata would silently drop the check.
	if err := m.writeSetupMarker(in.Index, setupMarker{QemuPID: q.PID, QemuCreated: q.Created,
		ValidUntil: time.Now().Add(time.Hour).Unix(), NextServices: &nextServiceExpect{Proxy: true}}); err != nil {
		t.Fatal(err)
	}
	start := func(wantFail bool) {
		t.Helper()
		done := false
		res, err := m.Start(t.Context(), in.Index, StartOptions{NoBridge: true, Timeout: time.Second * 15, Progress: func(p Progress) {
			if p.Step == "done" {
				done = true
			}
		}})
		rec, recordErr := m.readNextServiceBoot(in.Index)
		if recordErr != nil || !rec.names(q) || !rec.Expect.Proxy || rec.BootID != bootID || rec.Verified == wantFail {
			t.Fatalf("boot record=%+v error=%v", rec, recordErr)
		}
		if wantFail {
			if errs.CodeOf(err) != errs.NotReady || done || res != nil || !m.nextBootProxyPending(in.Index, q, func() string { return bootID }) {
				t.Fatalf("reported ready without a matching proxy receipt: res=%+v err=%v done=%t", res, err, done)
			}
			if rr, ok := m.readReady(in.Index); ok && rr.Done && rr.BootID == bootID {
				t.Fatal("marked failed boot ready")
			}
		} else if err != nil || !done || res == nil || res.Launched || m.nextBootProxyPending(in.Index, q, func() string { return bootID }) {
			t.Fatalf("valid receipt did not finish in-place: res=%+v err=%v done=%t", res, err, done)
		}
	}
	start(true)
	start(true)
	m.removeSetupMarker(in.Index) // ordinary adoption after expiry still cannot skip the saved requirement
	start(true)
	receiptBoot = testBootA
	failRead = true
	start(false)
	if failRead {
		t.Fatal("boot ID failure not injected")
	}
	bootID = testBootB // guest reboot inside the same QEMU; the old receipt must fail
	start(true)
	receiptBoot = testBootB
	start(false)
	receiptBoot = ""
	if _, err := m.Start(t.Context(), in.Index, StartOptions{NoBridge: true, Timeout: time.Second * 15}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("missing receipt on same-boot recheck: %v", err)
	}
	if r, err := m.readNextServiceBoot(in.Index); err != nil || r.Verified {
		t.Fatalf("failed recheck left the old success: %+v %v", r, err)
	}
	if queries != 7 {
		t.Fatalf("checked %d times, want seven", queries)
	}
}

func TestE25R3NewQEMUUsesItsOwnReceiptRequirements(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	i := in.Index
	old := host.Process{PID: 45, Created: 123}
	fresh := host.Process{PID: 45, Created: 456}
	if _, err := m.trackNextServiceBoot(i, old, testBootA, &nextServiceExpect{Proxy: true}); err != nil {
		t.Fatal(err)
	}
	if r, err := m.trackNextServiceBoot(i, fresh, testBootB, nil); r != nil || err != nil {
		t.Fatalf("plain adoption inherited another process's requirements: %+v %v", r, err)
	}
	if m.nextBootProxyPending(i, fresh, func() string { return testBootB }) {
		t.Fatal("reused PID held another boot")
	}
	tracked, err := m.trackNextServiceBoot(i, fresh, testBootB, &nextServiceExpect{Cleanup: true})
	if err != nil || tracked == nil || tracked.BootID != testBootB || tracked.Expect.Proxy || !tracked.Expect.Cleanup {
		t.Fatalf("new boot got stale requirements: %+v %v", tracked, err)
	}
}

func TestNextProxyStatusRequiresReceiptForCurrentGuest(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	var warnings logx.Collector
	m := New(r, logx.New(warnings.Sink()))
	in := nextBootInstance(t, m, CreateRequest{})
	i := in.Index
	q := host.Process{PID: 45, Created: 123}
	withVar(t, &statusBooted, func(*Manager, context.Context, int) (bool, bool) { return true, true })
	reads := 0
	id := testBootA
	withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) {
		reads++
		return true, id, false
	})
	m.ADB.Exec = (&nextBootFake{}).exec
	check := func(want string, probes int) {
		t.Helper()
		reads = 0
		got := m.instanceInfo(t.Context(), in, &q, nil)
		if !got.Booted || string(got.Status) != want || reads != probes {
			t.Fatalf("status=%s booted=%t boot reads=%d; want %s and %d reads", got.Status, got.Booted, reads, want, probes)
		}
	}
	path := m.nextServiceBootPath(i)
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if rec, err := m.trackNextServiceBoot(i, q, testBootA, nil); rec != nil || err != nil || len(warnings.Messages()) == 0 {
		t.Fatalf("corrupt record should only warn on plain adoption: %+v %v %v", rec, err, warnings.Messages())
	}
	check(string(StatusOnline), 0)
	// Expired tuning and no start lock: a failed first write has not
	// transferred this boot's proxy requirement out of the marker yet.
	mk := setupMarker{QemuPID: q.PID, QemuCreated: q.Created, ValidUntil: time.Now().Add(-time.Hour).Unix(),
		NextServices: &nextServiceExpect{Proxy: true}}
	if err := m.writeSetupMarker(i, mk); err != nil {
		t.Fatal(err)
	}
	check(string(StatusStarting), 0)
	q.Created++
	check(string(StatusOnline), 0)
	q.Created--
	rec, err := m.trackNextServiceBoot(i, q, testBootA, mk.NextServices)
	if err != nil || rec == nil || !rec.Expect.Proxy {
		t.Fatalf("lost launch intent: %+v %v", rec, err)
	}
	check(string(StatusStarting), 0)
	rec.Verified = true
	if err := m.writeNextServiceBoot(i, *rec); err != nil {
		t.Fatal(err)
	}
	m.removeSetupMarker(i)
	check(string(StatusOnline), 1)
	id = testBootB
	check(string(StatusStarting), 1)
	id = ""
	check(string(StatusStarting), 1)
	id = testBootA
	// A Start canceled before receipt verification cannot undo the prior
	// acknowledgement for the same process and kernel.
	if _, err := m.trackNextServiceBoot(i, q, id, nil); err != nil {
		t.Fatal(err)
	}
	check(string(StatusOnline), 1)
}
