package ksu

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

func TestTranslatorPlan(t *testing.T) {
	old := WindowsDigitalis
	t.Cleanup(func() { WindowsDigitalis = old })
	source, release, _ := playTestComponent(t)
	WindowsDigitalis = release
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
