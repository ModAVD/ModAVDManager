package emu

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"modavd/internal/appproxy"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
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
		got, err := m.ensureNextKernelSU(t.Context(), inst, mode, &progressor{}, guestpatch.Options{})
		// Finishing module installation is not itself a receipt check. A
		// normal launch carries the expected services to the final boot step.
		if !restart && got.services.cleanup {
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
