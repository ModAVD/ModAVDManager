// 合并自：next_create_adb_test.go、next_services_test.go

package emu

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/guestpatch"
	"modavd/internal/hostdns"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

// ==================== next_create_adb_test.go ====================
func TestNextCreateADBScope(t *testing.T) {
	for _, tc := range []struct {
		name string
		opt  StartOptions
		mode bootSetup
		next bool
		play bool
		ksu  string
		want bool
	}{
		{"create launches rooted Play", StartOptions{creating: true}, setupLaunched, true, true, "on", true},
		{"normal start", StartOptions{}, setupLaunched, true, true, "on", false},
		{"adopt", StartOptions{creating: true}, setupAdopted, true, true, "on", false},
		{"owed", StartOptions{creating: true}, setupOwed, true, true, "on", false},
		{"post-install reboot", StartOptions{creating: true, nextRestarted: true}, setupLaunched, true, true, "on", false},
		{"classic", StartOptions{creating: true}, setupLaunched, false, true, "on", false},
		{"non-Play", StartOptions{creating: true}, setupLaunched, true, false, "on", false},
		{"root off", StartOptions{creating: true}, setupLaunched, true, true, "off", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &avd.Instance{Engine: engine.Classic, Config: avd.NewIni()}
			if tc.next {
				in.Engine = engine.Next
			}
			if tc.play {
				in.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64")
			}
			if got := nextCreateNeedsADB(tc.opt, tc.mode, in, tc.ksu); got != (tc.want && root.CurrentPlatform().SDKEngine() == root.ClassicEngineName) {
				t.Fatalf("should probe = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestNextCreateInstallNeverReplayed(t *testing.T) {
	for _, r := range []adb.Result{
		{Out: "Module installed successfully!"},
		{Code: 1, Out: "MODAVD_MODULE_INSTALLED"},
		{Code: -1, Out: "timeout"},
		{Out: "MODAVD_MODULE_INSTALLED\nconnection reset"},
	} {
		installs := 0
		g := guestIO{
			shell: func(cmd string, _ time.Duration) adb.Result {
				if strings.Contains(cmd, "ksud module install") {
					installs++
					return r
				}
				return adb.Result{}
			},
			adb: func(time.Duration, ...string) adb.Result { return adb.Result{} },
		}
		trace := newBootTrace(time.Now(), "fixture", 3)
		trace.EnterRound()
		started, err := installNextModule(g, []byte("daemon"), []byte("module"), trace)
		if !started || err == nil || installs != 1 {
			t.Fatalf("ambiguous install %+v: started=%t err=%v calls=%d", r, started, err, installs)
		}
		seen := trace.Text()
		staged := strings.Index(seen, "phase=kernel-su-module-stage return status=ok")
		failed := strings.Index(seen, "phase=kernel-su-module-install return status=error")
		if staged < 0 || failed < staged || strings.Contains(seen, r.Out) {
			t.Fatalf("unsequenced or unredacted staging/install trace: %s", seen)
		}
	}
}

// ==================== next_services_test.go ====================
func noServices(t *testing.T) nextServicePayload {
	t.Helper()
	p, err := (nextServices{}).payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestE25Archive(t *testing.T) {
	profile := nextServices{clean: true, proxy: []byte(`{"server":"http://10.0.2.2:8899","apps":["org.example.test"]}`)}
	_, err := profile.payload("invalid", func(string) ([]byte, error) { return nil, errors.New("missing") })
	if errs.CodeOf(err) != errs.NotReady {
		t.Fatal(err)
	}
	payload, err := profile.payload("arm64-v8a", func(abi string) ([]byte, error) {
		if abi != "arm64-v8a" {
			t.Fatalf("wrong ABI: %s", abi)
		}
		return []byte("test guest binary"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	alias := []byte("alias")
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("original")), FixSHA256: guestpatch.SHA256Hex(alias)}
	b, err := nextModuleZip(rec, alias, nil, payload, nil)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(data)
		if sum, ok := payload.sums[f.Name]; ok && guestpatch.SHA256Hex(data) != sum {
			t.Fatal("wrong sum", f.Name)
		}
	}
	if len(files) != 8 || files[nextProxyFile] != "test guest binary" || files[nextProxyConfig] != string(profile.proxy) ||
		files[nextSEPolicyFile] != nextSEPolicyRule ||
		!strings.Contains(files[guest.AppKeepalive], "wm_pause_activity") || !strings.Contains(files["module.prop"], fmt.Sprintf("versionCode=%d", nextModuleVersion)) {
		t.Fatal("incomplete or unexpected module")
	}
	hook := files["boot-completed.sh"]
	postFS := files["post-fs-data.sh"]
	if !strings.Contains(hook, "/proc/cmdline") || !strings.Contains(postFS, "/proc/cmdline") ||
		strings.Contains(hook, "modavd.model=") || !strings.Contains(postFS, "modavd.model=") {
		t.Fatal("device selector belongs to post-fs-data; service selector belongs to boot-completed")
	}
	for _, want := range []string{contract.NextServiceBootArg + profile.id(), nextPrintkWrite, "su 2000", "id -u", "-s watch modavd-app-keepalive", "cleanup.lock",
		nextProxyFile + " start", payload.sums[nextProxyConfig], payload.sums[nextProxyFile], payload.sums[guest.AppKeepalive], "record_service proxy ready", "record_service cleanup ready"} {
		if !strings.Contains(hook, want) || strings.Contains(files["post-fs-data.sh"], want) {
			t.Errorf("wrong phase or missing: %s", want)
		}
	}
	for _, bad := range []string{"org.example.test", "10.0.2.2", "persist.logd", "logcat -b", "/data/local/tmp", "@WORKER@", "@CONFIG@", "@PROFILE@", "@DAEMON@"} {
		if strings.Contains(hook, bad) {
			t.Errorf("unexpected hook text %q", bad)
		}
	}
	if len(noServices(t).files) != 1 || string(noServices(t).files[0].data) != nextBootCompleted || strings.Contains(nextBufferScript(false), "32M") {
		t.Fatal("disabled profiles must omit payload, worker and expanded buffers")
	}
}

func TestE25PendingProfile(t *testing.T) {
	supportsBalloon := func() bool { return false }
	off := noServices(t)
	on, err := (nextServices{clean: true}).payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("stock")), FixSHA256: guestpatch.SHA256Hex([]byte("alias"))}
	probe := func(p nextServicePayload) string {
		out := fmt.Sprintf("versionCode=%d\noriginal=%s\nalias=%s\n%s  linker64.alias\n%s  %s\n", nextModuleVersion, rec.OrigSHA256, rec.FixSHA256, rec.FixSHA256, nextSEPolicySHA256, nextSEPolicyFile)
		for name, sum := range p.sums {
			if !strings.Contains(nextProbe, name) {
				t.Fatal("unprobed file", name)
			}
			out += sum + " *" + name + "\n"
		}
		return out
	}
	state, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result {
		return adb.Result{Out: "installed\n" + probe(on) + nextPendingMarker + "\n" + probe(off)}
	}})
	if err != nil || !state.hasServices(on) || !state.nextBootMatches(rec, nil, off, nil, supportsBalloon, true) || state.nextBootMatches(rec, nil, on, nil, supportsBalloon, true) {
		t.Fatal(state, err)
	}
	state.pending.services[guest.AppKeepalive] = on.sums[guest.AppKeepalive]
	if state.nextBootMatches(rec, nil, off, nil, supportsBalloon, true) {
		t.Error("accepted a stale pending worker")
	}
	state.pending.services = maps.Clone(on.sums)
	if !state.nextBootMatches(rec, nil, on, nil, supportsBalloon, true) {
		t.Error("staged a matching replacement again")
	}
	state.pending.services["boot-completed.sh"] = "stale"
	if state.nextBootMatches(rec, nil, on, nil, supportsBalloon, true) {
		t.Fatal("accepted suspect hook")
	}
}

func TestE25ABIAndLaunch(t *testing.T) {
	inst := &avd.Instance{Engine: engine.Next, Config: avd.NewIni(), Name: "mas_3"}
	if spec, _ := engine.For(engine.Next); proxyABI(inst) != spec.GuestABI {
		t.Fatal("missing ABI fallback")
	}
	inst.Config.Set("abi.type", "arm64-v8a")
	if proxyABI(inst) != "arm64-v8a" {
		t.Fatal("used host ABI")
	}
	if err := requireNextServices(inst, true); errs.CodeOf(err) != errs.Unsupported || requireNextServices(inst, false) != nil {
		t.Fatal("unsupported image")
	}
	if engine.Next.Runtime().Process == engine.DarwinNextProcess {
		if _, err := hostlaunch.NextArgs(inst.Name, 20030, 4096, hostlaunch.ArgsOptions{GPUMode: "host", NextPlay: true, NextRamdisk: "rd"}); errs.CodeOf(err) != errs.Unsupported {
			t.Fatal("Mac accepted a custom ramdisk")
		}
		return
	}
	inst.Config.Set("abi.type", "x86_64")
	inst.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64/")
	profile := nextServices{proxy: []byte("sensitive settings")}
	for _, tc := range []struct {
		ramdisk, id string
		want        bool
	}{
		{"rd", profile.id(), true}, {"rd", "bad arg", false}, {"", profile.id(), false}, {"rd", "", false},
	} {
		args, err := hostlaunch.NextArgs(inst.Name, 20030, 6144, hostlaunch.ArgsOptions{GPUMode: "host", NextPlay: true, NextRamdisk: tc.ramdisk, NextServiceID: tc.id})
		cmd := strings.Join(args, " ")
		if err != nil || slices.Index(args, "-append") < 0 || strings.Count(cmd, "-append") != 1 || strings.Contains(cmd, "sensitive") ||
			strings.Contains(cmd, contract.NextServiceBootArg) != tc.want || (tc.want && !strings.Contains(cmd, contract.NextServiceBootArg+profile.id())) {
			t.Fatal(args, err)
		}
	}
}

func TestE25R2PendingProxyStatus(t *testing.T) {
	s := appproxy.Setting{Enabled: true, Server: "http://10.0.2.2:8899", Apps: []string{"org.example.test"}}
	guest := &appproxy.Status{Running: true, ConfigSHA256: appproxy.ConfigSum(s.GuestConfig().Marshal())}
	if !nextProxyPending(s, nil) || nextProxyPending(s, guest) || !nextProxyPending(s, &appproxy.Status{}) {
		t.Fatal("missing or matching daemon reported incorrectly")
	}
	s.Apps = []string{"org.example.other"}
	if !nextProxyPending(s, guest) {
		t.Fatal("changed selection lacks a pending mark")
	}
	s.Enabled = false
	if !nextProxyPending(s, guest) || nextProxyPending(s, nil) {
		t.Fatal("off with old daemon should remain pending until it stops")
	}
}

func TestNextDNSArgs(t *testing.T) {
	server := func(addr string, ok bool) hostdns.Result {
		return hostdns.Result{Server: hostdns.Server{Addr: netip.MustParseAddr(addr)}, OK: ok}
	}
	ip := netip.MustParseAddr
	old := chooseDNS
	t.Cleanup(func() { chooseDNS = old })
	windows := engine.Next.Runtime().Process == engine.WindowsNextProcess
	for _, tc := range []struct {
		name, setting string
		plan          hostdns.Plan
		err           error
		want          []string
		asked         bool
	}{
		{"all answer", "auto", hostdns.Plan{System: []hostdns.Result{server("192.168.1.1", true)}}, nil, nil, true},
		{"first is dead", "auto", hostdns.Plan{Source: hostdns.System, Servers: []netip.Addr{ip("192.168.1.1"), ip("10.0.0.1")},
			System: []hostdns.Result{server("10.9.9.9", false), server("192.168.1.1", true), server("10.0.0.1", true)}}, nil, []string{"-dns-server", "192.168.1.1,10.0.0.1"}, true},
		{"public", "auto", hostdns.Plan{Source: hostdns.Public, Servers: []netip.Addr{ip("8.8.8.8")},
			System: []hostdns.Result{server("10.9.9.9", false)}}, nil, []string{"-dns-server", "8.8.8.8"}, true},
		{"nothing answers", "auto", hostdns.Plan{System: []hostdns.Result{server("10.9.9.9", false)}}, nil, nil, true},
		{"list unreadable", "auto", hostdns.Plan{}, errors.New("no list"), nil, true},
		{"off", "off", hostdns.Plan{}, nil, nil, false},
		{"pinned", "1.1.1.1,8.8.8.8", hostdns.Plan{}, nil, []string{"-dns-server", "1.1.1.1,8.8.8.8"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := false
			chooseDNS = func(context.Context) (hostdns.Plan, error) { asked = true; return tc.plan, tc.err }
			m := &Manager{Log: logx.Nop()}
			settings := instsettings.Defaults()
			settings.NextDNS = tc.setting
			checked, stop := m.beginNextDNS(t.Context(), engine.WindowsNextProcess, settings)
			defer stop()
			got := m.nextDNSArgs(0, settings, checked)
			want := tc.want
			if !tc.asked && !windows {
				want = nil
			}
			if !slices.Equal(got, want) || asked != tc.asked {
				t.Errorf("args %q, asked %t; want %q, %t", got, asked, want, tc.asked)
			}
		})
	}
	settings := instsettings.Defaults()
	for _, p := range []engine.ProcessModel{engine.LinuxNextProcess, engine.DarwinNextProcess} {
		if checked, _ := (&Manager{Log: logx.Nop()}).beginNextDNS(t.Context(), p, settings); checked != nil {
			t.Errorf("process %v asks the DNS servers", p)
		}
	}
}
