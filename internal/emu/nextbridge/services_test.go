package nextbridge

import (
	"bytes"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	ap "modavd/internal/appproxy"
	"modavd/internal/emu/appproxy"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/guesttune"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/guestpatch"
	"modavd/internal/jsonord"
)

func TestE25ProfileSelection(t *testing.T) {
	meta := jsonord.NewObject().Obj()
	if guesttune.KeepBackgroundApps(meta) || !KeepBackgroundApps(meta) {
		t.Fatal("classic off, untouched Next leaves background apps alone")
	}
	for _, tc := range []struct {
		v     *jsonord.Value
		clean bool
	}{
		{nil, false}, {jsonord.NewBool(true), false}, {jsonord.NewBool(false), true}, {jsonord.NewString("off"), false},
	} {
		if tc.v != nil {
			meta.Set(guesttune.AppKeepaliveKey, tc.v)
		}
		p, err := ServicesOf(meta)
		if err != nil || p.Clean != tc.clean || (p.ID() != "") != tc.clean {
			t.Fatal(p, err)
		}
	}
	meta.Set("diagnostics", jsonord.NewBool(true))
	s := ap.Setting{Enabled: true, Server: "http://10.0.2.2:8899"}
	meta.Set(ap.MetaKey, appproxy.SettingValue(nil, s))
	p, err := ServicesOf(meta)
	if err != nil || len(p.Proxy) != 0 || p.ID() != "" || p.Clean {
		t.Fatal(p, err)
	}
	s.Apps = []string{"org.example.test"}
	meta.Set(ap.MetaKey, appproxy.SettingValue(nil, s))
	active, err := ServicesOf(meta)
	if err != nil || !bytes.Equal(active.Proxy, s.GuestConfig().Marshal()) || p.ID() == active.ID() {
		t.Fatal(active, err)
	}
	s.Enabled = false
	meta.Set(ap.MetaKey, appproxy.SettingValue(nil, s))
	disabled, err := ServicesOf(meta)
	if err != nil || disabled.ID() != p.ID() {
		t.Fatal("disabled proxy must not be packed")
	}
	meta.Set(ap.MetaKey, jsonord.NewString("invalid"))
	if _, err := ServicesOf(meta); errs.CodeOf(err) != errs.MetadataUnreadable {
		t.Fatal(err)
	}
}

func TestE25ArchivePayload(t *testing.T) {
	profile := Profile{Clean: true, Proxy: []byte(`{"server":"http://10.0.2.2:8899","apps":["org.example.test"]}`)}
	_, err := profile.Payload("invalid", func(string) ([]byte, error) { return nil, errors.New("missing") })
	if errs.CodeOf(err) != errs.NotReady {
		t.Fatal(err)
	}
	payload, err := profile.Payload("arm64-v8a", func(abi string) ([]byte, error) {
		if abi != "arm64-v8a" {
			t.Fatalf("wrong ABI: %s", abi)
		}
		return []byte("test guest binary"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range payload.Files {
		files[f.Name] = string(f.Data)
		if sum, ok := payload.Sums[f.Name]; ok && guestpatch.SHA256Hex(f.Data) != sum {
			t.Fatal("wrong sum", f.Name)
		}
	}
	if len(files) != 4 || files[ProxyFile] != "test guest binary" || files[ProxyConfig] != string(profile.Proxy) ||
		!strings.Contains(files[guest.AppKeepalive], "wm_pause_activity") {
		t.Fatal("incomplete or unexpected payload")
	}
	hook := files["boot-completed.sh"]
	for _, want := range []string{contract.NextServiceBootArg + profile.ID(), "/proc/cmdline", "su 2000", "id -u", "-s watch modavd-app-keepalive", "cleanup.lock",
		ProxyFile + " start", payload.Sums[ProxyConfig], payload.Sums[ProxyFile], payload.Sums[guest.AppKeepalive], "record_service proxy ready", "record_service cleanup ready"} {
		if !strings.Contains(hook, want) {
			t.Errorf("missing hook text: %s", want)
		}
	}
	for _, bad := range []string{"org.example.test", "10.0.2.2", "persist.logd", "logcat -b", "/data/local/tmp", "@WORKER@", "@CONFIG@", "@PROFILE@", "@DAEMON@"} {
		if strings.Contains(hook, bad) {
			t.Errorf("unexpected hook text %q", bad)
		}
	}
	empty, err := (Profile{}).Payload("", nil)
	if err != nil || len(empty.Files) != 1 || string(empty.Files[0].Data) != BootCompleted || strings.Contains(BufferScript(false), "32M") {
		t.Fatal("disabled profiles must omit payload, worker and expanded buffers")
	}
}

func TestE25R2BootReceipts(t *testing.T) {
	if err := (Expect{}).Verify(nil, "/data/adb/modules/modavd", nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, output string
		expect       Expect
		code, warn   int
		abort        bool
	}{
		{"cleanup missing", "cleanup=missing\n", Expect{Cleanup: true}, 0, 1, false},
		{"proxy missing", "proxy=missing\n", Expect{Proxy: true}, 0, 0, true},
		{"proxy OK cleanup failed", "proxy=ready\ncleanup=failed\n", Expect{Proxy: true, Cleanup: true}, 0, 1, false},
		{"proxy failed cleanup OK", "proxy=failed\ncleanup=ready\n", Expect{Proxy: true, Cleanup: true}, 0, 0, true},
		{"unreadable cannot validate proxy", "proxy=ready\ncleanup=ready\n", Expect{Proxy: true, Cleanup: true}, 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			warnings := 0
			err := tc.expect.Verify(func(cmd string, timeout time.Duration) adb.Result {
				if !strings.Contains(cmd, "boot_id") || !strings.Contains(cmd, "service-$1.ready") ||
					!strings.Contains(cmd, "$boot:ready") || !strings.Contains(cmd, "20") ||
					strings.Contains(cmd, "@POLLS@") || strings.Contains(cmd, " start") || timeout != 7*time.Second {
					t.Fatalf("unexpected verification %q in %v", cmd, timeout)
				}
				return adb.Result{Code: tc.code, Out: tc.output}
			}, "/data/adb/modules/modavd", func() { warnings++ })
			if (err != nil) != tc.abort || warnings != tc.warn {
				t.Fatalf("err=%v warnings=%d", err, warnings)
			}
		})
	}
}

func TestE25R2DiagnosticsDoesNotChangePayload(t *testing.T) {
	meta := jsonord.NewObject().Obj()
	meta.Set(guesttune.AppKeepaliveKey, jsonord.NewBool(false))
	before, err := ServicesOf(meta)
	if err != nil {
		t.Fatal(err)
	}
	meta.Set("diagnostics", jsonord.NewBool(true))
	after, err := ServicesOf(meta)
	if err != nil {
		t.Fatal(err)
	}
	a, err := before.Payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := after.Payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID || !maps.Equal(a.Sums, b.Sums) || a.Expect != b.Expect {
		t.Fatal("diagnostics changed boot service selection or contents")
	}
}

func TestE25R2StaleAdoptedProfileNeverStarts(t *testing.T) {
	// Inspect the generated hook without executing it or any Android command.
	p := Profile{Clean: true}
	blob, err := p.Payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range blob.Files {
		if f.Name != "boot-completed.sh" {
			continue
		}
		s := string(f.Data)
		guard := strings.Index(s, `case " $(cat /proc/cmdline) " in`)
		stop := strings.Index(s, "*) exit 0 ;;")
		worker := strings.Index(s, "start_cleanup()")
		if guard < 0 || stop <= guard || worker <= stop || !strings.Contains(s, contract.NextServiceBootArg+p.ID()) {
			t.Fatal("stale profile guard must precede all worker starts")
		}
		return
	}
	t.Fatal("missing boot hook")
}

func TestE25R3UnknownGuestBootCannotConfirmRequiredProxy(t *testing.T) {
	// No command is run if Start has no boot ID to pin it to.
	unexpected := func(string, time.Duration) adb.Result {
		t.Fatal("unexpected guest command")
		return adb.Result{}
	}
	if err := (Expect{Proxy: true}).Verify(unexpected, "/data/adb/modules/modavd", nil, ""); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("unknown boot ID without rejection: %v", err)
	}
	warned := false
	if err := (Expect{Cleanup: true}).Verify(unexpected, "/data/adb/modules/modavd", func() { warned = true }, ""); err != nil || !warned {
		t.Fatalf("cleanup with unknown boot should only warn: %v warned=%t", err, warned)
	}
}
