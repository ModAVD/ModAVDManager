package emu

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/guestpatch"
	"modavd/internal/jsonord"
)

func noServices(t *testing.T) nextServicePayload {
	t.Helper()
	p, err := (nextServices{}).payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestE25ProfileSelection(t *testing.T) {
	meta := jsonord.NewObject().Obj()
	if keepBackgroundApps(meta) || !nextKeepBackgroundApps(meta) {
		t.Fatal("classic off, untouched Next leaves background apps alone")
	}
	for _, tc := range []struct {
		v     *jsonord.Value
		clean bool
	}{
		{nil, false}, {jsonord.NewBool(true), false}, {jsonord.NewBool(false), true}, {jsonord.NewString("off"), false},
	} {
		if tc.v != nil {
			meta.Set(appKeepaliveKey, tc.v)
		}
		p, err := nextServicesOf(meta)
		if err != nil || p.clean != tc.clean || (p.id() != "") != tc.clean {
			t.Fatal(p, err)
		}
	}
	meta.Set("diagnostics", jsonord.NewBool(true))
	s := appproxy.Setting{Enabled: true, Server: "http://10.0.2.2:8899"}
	meta.Set(appproxy.MetaKey, settingValue(nil, s))
	p, err := nextServicesOf(meta)
	if err != nil || len(p.proxy) != 0 || p.id() != "" || p.clean {
		t.Fatal(p, err)
	}
	s.Apps = []string{"org.example.test"}
	meta.Set(appproxy.MetaKey, settingValue(nil, s))
	active, err := nextServicesOf(meta)
	if err != nil || !bytes.Equal(active.proxy, s.GuestConfig().Marshal()) || p.id() == active.id() {
		t.Fatal(active, err)
	}
	s.Enabled = false
	meta.Set(appproxy.MetaKey, settingValue(nil, s))
	disabled, err := nextServicesOf(meta)
	if err != nil || disabled.id() != p.id() {
		t.Fatal("disabled proxy must not be packed")
	}
	meta.Set(appproxy.MetaKey, jsonord.NewString("invalid"))
	if _, err := nextServicesOf(meta); errs.CodeOf(err) != errs.MetadataUnreadable {
		t.Fatal(err)
	}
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
	if len(files) != 7 || files[nextProxyFile] != "test guest binary" || files[nextProxyConfig] != string(profile.proxy) ||
		!strings.Contains(files[guest.AppKeepalive], "wm_pause_activity") || !strings.Contains(files["module.prop"], fmt.Sprintf("versionCode=%d", nextModuleVersion)) {
		t.Fatal("incomplete or unexpected module")
	}
	hook := files["boot-completed.sh"]
	for _, want := range []string{nextServiceArg + profile.id(), "/proc/cmdline", nextPrintkWrite, "su 2000", "id -u", "-s watch modavd-app-keepalive", "cleanup.lock",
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
		out := fmt.Sprintf("versionCode=%d\noriginal=%s\nalias=%s\n%s  linker64.alias\n", nextModuleVersion, rec.OrigSHA256, rec.FixSHA256, rec.FixSHA256)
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
	if err != nil || !state.hasServices(on) || !state.nextBootMatches(rec, nil, off, nil, supportsBalloon) || state.nextBootMatches(rec, nil, on, nil, supportsBalloon) {
		t.Fatal(state, err)
	}
	state.pending.services[guest.AppKeepalive] = on.sums[guest.AppKeepalive]
	if state.nextBootMatches(rec, nil, off, nil, supportsBalloon) {
		t.Error("accepted a stale pending worker")
	}
	state.pending.services = maps.Clone(on.sums)
	if !state.nextBootMatches(rec, nil, on, nil, supportsBalloon) {
		t.Error("staged a matching replacement again")
	}
	state.pending.services["boot-completed.sh"] = "stale"
	if state.nextBootMatches(rec, nil, on, nil, supportsBalloon) {
		t.Fatal("accepted suspect hook")
	}
}

func TestE25ABIAndLaunch(t *testing.T) {
	inst := &avd.Instance{Engine: engine.Next, Config: avd.NewIni(), Name: "mas_3"}
	if proxyABI(inst) != "x86_64" {
		t.Fatal("missing ABI fallback")
	}
	inst.Config.Set("abi.type", "arm64-v8a")
	if proxyABI(inst) != "arm64-v8a" {
		t.Fatal("used host ABI")
	}
	if err := requireNextServices(inst, true); errs.CodeOf(err) != errs.Unsupported || requireNextServices(inst, false) != nil {
		t.Fatal("unsupported image")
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
		args, err := launchArgsFor(engine.Next, inst, 20030, 6144, launchOptions{gpuMode: "host", nextRamdisk: tc.ramdisk, nextServiceID: tc.id})
		cmd := strings.Join(args, " ")
		if err != nil || slices.Index(args, "-append") < 0 || strings.Count(cmd, "-append") != 1 || strings.Contains(cmd, "sensitive") ||
			strings.Contains(cmd, nextServiceArg) != tc.want || (tc.want && !strings.Contains(cmd, nextServiceArg+profile.id())) {
			t.Fatal(args, err)
		}
	}
}

func TestE25R2BootReceipts(t *testing.T) {
	if err := (nextServiceExpect{}).verify(guestIO{}, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, output string
		expect       nextServiceExpect
		code, warn   int
		abort        bool
	}{
		{"cleanup missing", "cleanup=missing\n", nextServiceExpect{Cleanup: true}, 0, 1, false},
		{"proxy missing", "proxy=missing\n", nextServiceExpect{Proxy: true}, 0, 0, true},
		{"proxy OK cleanup failed", "proxy=ready\ncleanup=failed\n", nextServiceExpect{Proxy: true, Cleanup: true}, 0, 1, false},
		{"proxy failed cleanup OK", "proxy=failed\ncleanup=ready\n", nextServiceExpect{Proxy: true, Cleanup: true}, 0, 0, true},
		{"unreadable cannot validate proxy", "proxy=ready\ncleanup=ready\n", nextServiceExpect{Proxy: true, Cleanup: true}, 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			warnings := 0
			err := tc.expect.verify(guestIO{shell: func(cmd string, timeout time.Duration) adb.Result {
				if !strings.Contains(cmd, "boot_id") || !strings.Contains(cmd, "service-$1.ready") ||
					!strings.Contains(cmd, "$boot:ready") || !strings.Contains(cmd, "20") ||
					strings.Contains(cmd, "@POLLS@") || strings.Contains(cmd, " start") || timeout != 7*time.Second {
					t.Fatalf("unexpected verification %q in %v", cmd, timeout)
				}
				return adb.Result{Code: tc.code, Out: tc.output}
			}}, func() { warnings++ })
			if (err != nil) != tc.abort || warnings != tc.warn {
				t.Fatalf("err=%v warnings=%d", err, warnings)
			}
		})
	}
}

func TestE25R2DiagnosticsDoesNotChangePayload(t *testing.T) {
	meta := jsonord.NewObject().Obj()
	meta.Set(appKeepaliveKey, jsonord.NewBool(false))
	before, err := nextServicesOf(meta)
	if err != nil {
		t.Fatal(err)
	}
	meta.Set("diagnostics", jsonord.NewBool(true))
	after, err := nextServicesOf(meta)
	if err != nil {
		t.Fatal(err)
	}
	a, err := before.payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := after.payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.id != b.id || !maps.Equal(a.sums, b.sums) || a.expect != b.expect {
		t.Fatal("diagnostics changed boot service selection or contents")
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

func TestE25R2StaleAdoptedProfileNeverStarts(t *testing.T) {
	// Inspect the generated hook without executing it or any Android command.
	p := nextServices{clean: true}
	blob, err := p.payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range blob.files {
		if f.name != "boot-completed.sh" {
			continue
		}
		s := string(f.data)
		guard := strings.Index(s, `case " $(cat /proc/cmdline) " in`)
		stop := strings.Index(s, "*) exit 0 ;;")
		worker := strings.Index(s, "start_cleanup()")
		if guard < 0 || stop <= guard || worker <= stop || !strings.Contains(s, nextServiceArg+p.id()) {
			t.Fatal("stale profile guard must precede all worker starts")
		}
		return
	}
	t.Fatal("missing boot hook")
}

func TestE25R3UnknownGuestBootCannotConfirmRequiredProxy(t *testing.T) {
	// No command is run if Start has no boot ID to pin it to.
	if err := (nextServiceExpect{Proxy: true}).verify(guestIO{}, nil, ""); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("unknown boot ID without rejection: %v", err)
	}
	warned := false
	if err := (nextServiceExpect{Cleanup: true}).verify(guestIO{}, func() { warned = true }, ""); err != nil || !warned {
		t.Fatalf("cleanup with unknown boot should only warn: %v warned=%t", err, warned)
	}
}
