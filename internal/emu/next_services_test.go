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
	if err != nil || len(p.proxy) != 0 || !p.diagnostics || p.clean {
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
	profile := nextServices{clean: true, diagnostics: true, proxy: []byte(`{"server":"http://10.0.2.2:8899","apps":["org.example.test"]}`)}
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
	b, err := nextModuleZip(rec, alias, nil, payload)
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
		nextProxyFile + " start", payload.sums[nextProxyConfig], payload.sums[nextProxyFile], payload.sums[guest.AppKeepalive], nextBufferScript(true), "services.ready"} {
		if !strings.Contains(hook, want) || strings.Contains(files["post-fs-data.sh"], want) {
			t.Errorf("wrong phase or missing: %s", want)
		}
	}
	for _, bad := range []string{"org.example.test", "10.0.2.2", "persist.logd", "/data/local/tmp", "@WORKER@", "@CONFIG@", "@PROFILE@", "@DAEMON@"} {
		if strings.Contains(hook, bad) {
			t.Errorf("unexpected hook text %q", bad)
		}
	}
	if len(noServices(t).files) != 1 || string(noServices(t).files[0].data) != nextBootCompleted || strings.Contains(nextBufferScript(false), "32M") {
		t.Fatal("disabled profiles must omit payload, worker and expanded buffers")
	}
}

func TestE25PendingProfile(t *testing.T) {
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
	if err != nil || !state.hasServices(on) || !state.nextBootMatches(rec, nil, off) || state.nextBootMatches(rec, nil, on) {
		t.Fatal(state, err)
	}
	state.pending.services[guest.AppKeepalive] = on.sums[guest.AppKeepalive]
	if state.nextBootMatches(rec, nil, off) {
		t.Error("accepted a stale pending worker")
	}
	state.pending.services = maps.Clone(on.sums)
	if !state.nextBootMatches(rec, nil, on) {
		t.Error("staged a matching replacement again")
	}
	state.pending.services["boot-completed.sh"] = "stale"
	if state.nextBootMatches(rec, nil, on) {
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

func TestE25BootReceipt(t *testing.T) {
	payload, err := (nextServices{diagnostics: true}).payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := noServices(t).verify(guestIO{}); err != nil {
		t.Fatal(err)
	}
	for _, code := range []int{0, 1} {
		err := payload.verify(guestIO{shell: func(cmd string, timeout time.Duration) adb.Result {
			if !strings.Contains(cmd, "boot_id") || !strings.Contains(cmd, "services.ready") || strings.Contains(cmd, " start") || timeout <= 0 {
				t.Fatalf("unexpected verification %q", cmd)
			}
			return adb.Result{Code: code}
		}})
		if (err != nil) != (code != 0) {
			t.Fatalf("code=%d error=%v", code, err)
		}
	}
}
