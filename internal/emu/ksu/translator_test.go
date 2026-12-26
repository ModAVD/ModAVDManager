package ksu

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

func writeTranslatorManifest(t *testing.T, r *root.Root, digest string) {
	t.Helper()
	data := fmt.Sprintf(`{"components":{"digitalis":{"version":"2.3.4","files":{"sdk/emulator/engine-next/digitalis/SHA256SUMS":{"size":1,"sha256":"%s"}}}}}`, digest)
	if err := os.WriteFile(r.ManifestPath(), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestTranslatorPlan(t *testing.T) {
	_, source, component := playTestComponent(t)
	const (
		packed = iota
		absent
		damaged
	)
	for _, tc := range []struct {
		name, line          string
		bridged             bool
		component           int
		want                bool // asks for Digitalis
		reason              string
		fallback, warn, err bool
	}{
		{name: "default", want: true},
		{name: "auto", line: `next_translator = "auto"`, want: true},
		{name: "digitalis", line: `next_translator = "digitalis"`, want: true},
		{name: "google", line: `next_translator = "google"`},
		{name: "typo", line: `next_translator = "gogle"`, reason: whySetting},
		{name: "broken file", line: `next_translator = `, reason: whySetting},
		{name: "table patch written out", line: `ndk_table_patch = true`, want: true},
		{name: "bridge", bridged: true, reason: whyBridge},
		{name: "bridge, digitalis", line: `next_translator = "digitalis"`, bridged: true, reason: whyBridge, warn: true},
		{name: "no KernelSU", line: `next_kernelsu = "off"`, reason: whyKernelSUOff},
		{name: "no KernelSU, digitalis", line: "next_kernelsu = \"off\"\nnext_translator = \"digitalis\"", reason: whyKernelSUOff, fallback: true, warn: true},
		{name: "old package", component: absent, reason: whyMissing},
		{name: "old package, google", line: `next_translator = "google"`, component: absent},
		{name: "old package, digitalis", line: `next_translator = "digitalis"`, component: absent, reason: whyMissing, fallback: true, err: true},
		{name: "damaged", component: damaged, reason: whyInvalid, fallback: true, warn: true},
		{name: "damaged, digitalis", line: `next_translator = "digitalis"`, component: damaged, reason: whyInvalid, fallback: true, err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := Service{Root: &root.Root{Dir: t.TempDir()}}
			in := &avd.Instance{Dir: t.TempDir(), Index: 1}
			if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[guest]\n"+tc.line+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			dir := PlayDigitalisDir(svc.Root.EngineEmulatorDir())
			if err := os.CopyFS(dir, os.DirFS(source)); err != nil {
				t.Fatal(err)
			}
			writeTranslatorManifest(t, svc.Root, component.Digest)
			switch tc.component {
			case absent:
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			case damaged:
				if err := os.WriteFile(filepath.Join(dir, digitalisLibrary), []byte("damaged"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			settings, _ := instsettings.Load(in.Dir, nil)
			p := svc.planPlayTranslator(in, &settings, tc.bridged, false)
			if (p.component != nil) != tc.want || !settings.NDKTablePatch || p.status.Reason != tc.reason ||
				p.status.Fallback != tc.fallback || (p.warning != "") != tc.warn || (p.Err != nil) != tc.err {
				t.Fatalf("plan %+v, table patch %t", p, settings.NDKTablePatch)
			}
			if tc.err && errs.CodeOf(p.Err) != errs.NotReady {
				t.Fatal(p.Err)
			}
		})
	}
}

// The record is copied into problem reports.
func TestTranslatorStateIsSanitized(t *testing.T) {
	dir := t.TempDir()
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, translatorStateName), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if s := LastTranslatorStatus(dir); s.Actual != translatorUnknown {
		t.Fatal(s)
	}
	write(`{"actual":"other","version":"1.0","reason":"E:\\somewhere\\else","detail":"mount-lib64"}`)
	if s := LastTranslatorStatus(dir); s.Actual != translatorUnknown || s.Version != "1.0" || s.Reason != "" || s.Detail != "mount-lib64" {
		t.Fatalf("%+v", s)
	}
	write("{broken")
	if s := LastTranslatorStatus(dir); s.Actual != translatorUnknown {
		t.Fatal(s)
	}
}

func TestTranslatorLegacyUpgrade(t *testing.T) {
	in := &avd.Instance{Dir: t.TempDir()}
	svc := Service{Root: &root.Root{Dir: t.TempDir()}}
	_, source, release := playTestComponent(t)
	writeTranslatorManifest(t, svc.Root, release.Digest)
	if err := os.CopyFS(PlayDigitalisDir(svc.Root.EngineEmulatorDir()), os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	settings := instsettings.Defaults()
	for _, tc := range []struct {
		record, digest string
	}{
		{`{"actual":"digitalis","version":"1.0.2"}`, "e2cea45087198144b8b0d3bdd60a2c29dbb7dc4f7729ac72a2c35320daa72fc4"},
		{`{"actual":"digitalis","version":"1.1.0"}`, "454f27b7eb42aac7f044e9f9f42a80c00867497ec7a5d0fc8d6f191626427523"},
		{`{"actual":"google","version":"1.1.0"}`, ""},
		{`{"actual":"digitalis","version":"1.0.2","reason":"verify_failed"}`, ""},
		{`{"actual":"digitalis","version":"9.9.9"}`, ""},
		{fmt.Sprintf(`{"actual":"unknown","verified":{"digest":"%s extra","version":"old","library":"%s","runner":"%s"}}`,
			strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)), ""},
	} {
		if err := os.WriteFile(filepath.Join(in.Dir, translatorStateName), []byte(tc.record), 0600); err != nil {
			t.Fatal(err)
		}
		plan := svc.planPlayTranslator(in, &settings, false, false)
		svc.TranslatorLaunched(in, plan)
		for _, p := range []*TranslatorPlan{plan, svc.planPlayTranslator(in, &settings, false, false)} {
			if p.PreviousDigest() != tc.digest || p.Digest() != release.Digest {
				t.Fatalf("record %s: %q, %q", tc.record, p.PreviousDigest(), p.Digest())
			}
		}
	}
}
