//go:build windows

package emu

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/guestfix"
	"modavd/internal/emu/ksu"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
)

const (
	testDigitalisLib    = "system/lib64/libberberis_arm64.so"
	testDigitalisRunner = "system/bin/berberis_program_runner_binfmt_misc_arm64"
	testDigitalisModule = "/data/adb/modules/modavd_digitalis"
	testStockRunner     = "./system/bin/ndk_translation_program_runner_binfmt_misc_arm64"
)

// packDigitalis puts a synthetic component into the package and pins it.
func packDigitalis(t *testing.T, m *Manager, build string) string {
	t.Helper()
	dir := ksu.PlayDigitalisDir(m.Root.EngineEmulatorDir())
	manifest := ""
	for _, name := range []string{testDigitalisLib, testDigitalisRunner} {
		writeTestFile(t, filepath.Join(dir, name), build+name)
		manifest += guestpatch.SHA256Hex([]byte(build+name)) + "  " + name + "\n"
	}
	writeTestFile(t, filepath.Join(dir, "SHA256SUMS"), manifest)
	withVar(t, &ksu.WindowsDigitalis, ksu.DigitalisRelease{Digest: guestpatch.SHA256Hex([]byte(manifest)), Version: build})
	return dir
}

// translatorGuest is a guest that keeps its modules over cold boots and acts
// out the module's hook: only the outcome of the mount is scripted.
type translatorGuest struct {
	nextBootFake
	outcome       string // of a boot that mounts: ok, or the hook's words, or verify / hang
	pushed        map[string]string
	live, pending map[string]string
	installs      int
	disabled      bool
	starting      bool
	dead          bool // the probe gets no complete answer
	entry, result string
	requested     string
}

const stockEntry = "libndk_translation.so"

func (g *translatorGuest) boot(digest string) {
	if g.pending != nil {
		g.live, g.pending, g.starting = g.pending, nil, false
	}
	g.entry, g.result, g.requested = stockEntry, "", digest
	if digest == "" || g.disabled || g.live["payload/SHA256SUMS"] != digest {
		return
	}
	switch {
	case g.starting:
		g.result = "interrupted"
	case g.outcome == "ok" || g.outcome == "verify":
		g.entry, g.result = "libberberis_arm64.so", "selected"
	case g.outcome == "hang":
		g.entry, g.starting = "libberberis_arm64.so", true
	default:
		g.result = g.outcome
	}
}

func (g *translatorGuest) exec(ctx context.Context, args []string, out, errOut io.Writer) int {
	cmd := strings.Join(args, " ")
	for k, a := range args {
		if a == "push" && strings.HasSuffix(args[k+1], "modavd.zip") {
			g.pushed = nil
			z, err := zip.OpenReader(args[k+1])
			if err != nil {
				return 1
			}
			defer z.Close()
			sums := map[string]string{}
			for _, f := range z.File {
				in, _ := f.Open()
				b, _ := io.ReadAll(in)
				in.Close()
				sums[f.Name] = guestpatch.SHA256Hex(b)
				if f.Name == "module.prop" && strings.Contains(string(b), "id=modavd_digitalis\n") {
					g.pushed = sums
				}
			}
			return 0
		}
	}
	switch {
	case strings.Contains(cmd, "MODAVD_MODULE_INSTALLED") && g.pushed != nil:
		for _, bad := range g.fail {
			if strings.Contains(cmd, bad) {
				return 1
			}
		}
		g.installs++
		g.pending, g.pushed = g.pushed, nil
	case strings.Contains(cmd, "echo zygote\n"):
		if g.dead {
			fmt.Fprintln(out, "installed")
			return 0
		}
		fmt.Fprintln(out, "installed")
		for dir, sums := range map[string]map[string]string{testDigitalisModule: g.live, "/data/adb/modules_update/modavd_digitalis": g.pending} {
			if sums == nil {
				continue
			}
			fmt.Fprintln(out, "dir="+dir)
			if g.disabled && dir == testDigitalisModule {
				fmt.Fprintln(out, "disabled")
			}
			for _, name := range []string{"module.prop", "post-fs-data.sh", "boot-completed.sh", "payload/SHA256SUMS"} {
				fmt.Fprintln(out, sums[name]+"  "+name)
			}
		}
		fmt.Fprintln(out, "zygote")
		if g.requested != "" && strings.Contains(cmd, "modavd.digitalis="+g.requested) {
			fmt.Fprintln(out, "requested")
		}
		fmt.Fprintln(out, "boot=this\nentry="+g.entry)
		if g.starting {
			fmt.Fprintln(out, "starting")
		}
		if g.result != "" {
			fmt.Fprintln(out, "result=this "+g.result)
		}
		if g.entry == stockEntry || g.outcome == "verify" {
			fmt.Fprintln(out, "mapped=google")
		} else {
			fmt.Fprintln(out, "mapped=digitalis")
		}
		fmt.Fprintln(out, g.live["payload/"+testDigitalisLib]+"  "+testDigitalisLib)
		fmt.Fprintln(out, g.live["payload/"+testDigitalisRunner]+"  "+testStockRunner)
		fmt.Fprintln(out, "end")
		return 0
	case strings.Contains(cmd, "rmdir "+testDigitalisModule+"/.digitalis-starting"):
		g.starting = false
		return 0
	case strings.HasSuffix(cmd, "getprop ro.dalvik.vm.native.bridge; getprop ro.berberis.version"):
		fmt.Fprintln(out, g.entry+"\n16.0.0")
		return 0
	}
	return g.nextBootFake.exec(ctx, args, out, errOut)
}

type translatorFixture struct {
	t     *testing.T
	m     *Manager
	in    *avd.Instance
	guest *translatorGuest
	warns []string
}

func newTranslatorFixture(t *testing.T) *translatorFixture {
	t.Helper()
	r, _ := portPlanRoot(t)
	f := &translatorFixture{t: t, guest: &translatorGuest{outcome: "ok", entry: stockEntry}}
	f.m = New(r, logx.New(func(l logx.Level, msg string) {
		if l == logx.Warn && (strings.Contains(msg, "转译") || strings.Contains(msg, "Digitalis")) {
			f.warns = append(f.warns, msg)
		}
	}))
	noQemuProcesses(t)
	fakeNextQemu(t)
	fastDebloatWait(t)
	withVar(t, &translatorProbeRetry, time.Millisecond)
	f.in = nextBootInstance(t, f.m, CreateRequest{})
	f.m.ADB.Exec = f.guest.exec
	return f
}

func (f *translatorFixture) set(line string) {
	f.t.Helper()
	writeTestFile(f.t, instsettings.Path(f.in.Dir), "[guest]\n"+line+"\n")
}

// boot is one cold boot: the plan, the hook, the after-boot setup and the record.
func (f *translatorFixture) boot(google bool) (*translatorPlan, afterBootResult, error) {
	f.t.Helper()
	f.warns = nil
	settings := f.m.bootSettings(f.in)
	plan := f.m.planTranslator(f.in, &settings, f.in.NextBridge != "", google)
	digest := ""
	if plan.component != nil {
		digest = plan.component.Digest
	}
	if patched := len(nextLibraryPlan(guestfix.PatchOptions(settings))) > 1; patched == (digest != "") {
		f.t.Fatal("the Google table patch must go exactly with the Google translator")
	}
	f.guest.boot(digest)
	f.m.translatorLaunched(f.in, plan)
	ctx := context.WithValue(f.t.Context(), translatorPlanKey{}, plan)
	ab, err := f.m.afterBoot(ctx, f.in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
	if err == nil && !ab.nextRestart {
		f.m.recordTranslator(ctx, f.in, plan, setupLaunched)
	}
	return plan, ab, err
}

func (f *translatorFixture) expect(step, actual, reason string, fallback bool, warns int) {
	f.t.Helper()
	s := LastTranslatorStatus(f.in.Dir)
	if s.Actual != actual || s.Reason != reason || s.Fallback != fallback || s.Version == "" {
		f.t.Fatalf("%s: status %+v, want %s %q fallback=%t", step, s, actual, reason, fallback)
	}
	if len(f.warns) != warns {
		f.t.Fatalf("%s: warnings %q, want %d", step, f.warns, warns)
	}
}

func TestTranslatorPlan(t *testing.T) {
	f := newTranslatorFixture(t)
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
			f.t = t
			f.set(tc.line)
			dir := packDigitalis(t, f.m, "a")
			switch tc.component {
			case absent:
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			case damaged:
				writeTestFile(t, filepath.Join(dir, testDigitalisLib), "damaged")
			}
			settings, _ := instsettings.Load(f.in.Dir, nil)
			p := f.m.planTranslator(f.in, &settings, tc.bridged, false)
			if (p.component != nil) != tc.want || settings.NDKTablePatch == tc.want || p.status.Reason != tc.reason ||
				p.status.Fallback != tc.fallback || (p.warning != "") != tc.warn || (p.err != nil) != tc.err {
				t.Fatalf("plan %+v, table patch %t", p, settings.NDKTablePatch)
			}
			// An impossible explicit choice stops the launch before anything is started.
			if tc.err {
				ctx := context.WithValue(t.Context(), translatorPlanKey{}, p)
				if _, err := f.m.launchPlanFor(ctx, f.in, settings, 4096, false); errs.CodeOf(err) != errs.NotReady {
					t.Fatal(err)
				}
			}
		})
	}
	classic := *f.in
	classic.Engine = ""
	if s := instsettings.Defaults(); f.m.planTranslator(&classic, &s, false, false) != nil || !s.NDKTablePatch {
		t.Fatal("touched another kind of instance")
	}
}

// The ordinary way in: staged on one boot, used from the next, no boot of its own.
func TestTranslatorDefaultSwitch(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "a")
	for k, want := range []struct {
		actual, reason string
	}{{translatorGoogle, whyPending}, {translatorDigitalis, ""}, {translatorDigitalis, ""}} {
		_, ab, err := f.boot(false)
		if err != nil || ab.nextRestart || f.guest.installs != 1 {
			t.Fatal(k, err, ab.nextRestart, f.guest.installs)
		}
		if k == 0 {
			// Google's version is not read on a boot that only stages.
			if s := LastTranslatorStatus(f.in.Dir); s.Actual != want.actual || s.Reason != want.reason || s.Fallback || len(f.warns) != 0 {
				t.Fatal(s, f.warns)
			}
			continue
		}
		f.expect(fmt.Sprint(k), want.actual, want.reason, false, 0)
	}
	// By hand back to Google: no guest change is needed.
	f.set(`next_translator = "google"`)
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
		t.Fatal(err)
	}
	f.expect("google", translatorGoogle, "", false, 0)
	if f.guest.count("echo zygote\n") != 0 && f.guest.installs != 1 {
		t.Fatal("touched the module")
	}
	// A new component is staged over the old one.
	f.set(`next_translator = "auto"`)
	packDigitalis(t, f.m, "b")
	for range 2 {
		if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
			t.Fatal(err)
		}
	}
	f.expect("new component", translatorDigitalis, "", false, 0)
	if f.guest.installs != 2 {
		t.Fatal(f.guest.installs)
	}
}

// A new instance restarts once for KernelSU anyway: the module goes along.
func TestTranslatorSharesSetupRestart(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "a")
	f.guest.ksuRestart = true
	if _, ab, err := f.boot(false); err != nil || !ab.nextRestart || ab.translatorFallback || f.guest.installs != 1 {
		t.Fatal(err, ab, f.guest.installs)
	}
	f.guest.ksuRestart = false
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
		t.Fatal(err)
	}
	f.expect("after the shared restart", translatorDigitalis, "", false, 0)
}

func TestTranslatorQuietWithoutComponent(t *testing.T) {
	f := newTranslatorFixture(t)
	for range 2 {
		if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
			t.Fatal(err)
		}
		f.expect("old package", translatorGoogle, whyMissing, false, 0)
	}
	if f.guest.count("modavd_digitalis") != 0 || f.guest.installs != 0 {
		t.Fatal("touched the guest")
	}
}

// Every kind of failure: this start succeeds on Google with one warning, the
// next ones do not try the same files again, other files get one more try.
func TestTranslatorAutomaticFallback(t *testing.T) {
	for _, tc := range []struct {
		name, outcome, reason, detail string
		sticky, restart               bool
	}{
		{"mount", "failed mount-lib64", whyMount, "mount-lib64", true, false},
		{"image", "unsupported stock-files", whyImage, "stock-files", true, false},
		{"unfinished boot", "hang", whyInterrupted, "", true, false},
		{"check after boot", "verify", whyVerify, "", true, true},
		{"conflict", "conflict ndk-table-patch", whyConflict, "ndk-table-patch", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTranslatorFixture(t)
			packDigitalis(t, f.m, "a")
			if _, _, err := f.boot(false); err != nil {
				t.Fatal(err)
			}
			f.guest.outcome = tc.outcome
			if tc.outcome == "hang" {
				// Android never came up; the user started the instance again.
				f.guest.boot(ksu.WindowsDigitalis.Digest)
			}
			_, ab, err := f.boot(false)
			if err != nil || ab.nextRestart != tc.restart || ab.translatorFallback != tc.restart || len(f.warns) != 1 {
				t.Fatal(err, ab.nextRestart, f.warns)
			}
			if tc.restart {
				if p, ab, err := f.boot(true); err != nil || ab.nextRestart || p.component != nil {
					t.Fatal(err, ab)
				}
				f.expect("restart", translatorGoogle, tc.reason, true, 0)
			} else if s := LastTranslatorStatus(f.in.Dir); s.Actual != translatorGoogle || !s.Fallback || s.Reason != tc.reason || s.Detail != tc.detail {
				t.Fatalf("%+v", s)
			}
			if f.guest.starting {
				t.Fatal("left the marker behind after recording the failure")
			}
			p, ab, err := f.boot(false)
			if err != nil || ab.nextRestart || (p.component == nil) != tc.sticky {
				t.Fatal("retry:", err, p)
			}
			if !tc.sticky {
				return
			}
			f.expect("same component", translatorGoogle, tc.reason, true, 0)
			f.guest.outcome = "ok"
			packDigitalis(t, f.m, "b")
			for range 2 {
				if _, _, err := f.boot(false); err != nil {
					t.Fatal(err)
				}
			}
			f.expect("new component", translatorDigitalis, "", false, 0)
			if readTranslatorState(f.in.Dir).Failed != nil {
				t.Fatal("kept an old failure after a verified boot")
			}
		})
	}
}

// Choosing again is the way to retry the same files.
func TestTranslatorSetAgainRetries(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "a")
	_, _, _ = f.boot(false)
	f.guest.outcome = "failed mount-lib64"
	_, _, _ = f.boot(false)
	if p, _, _ := f.boot(false); p.component != nil {
		t.Fatal("tried again by itself")
	}
	for _, v := range []string{"google", "auto"} {
		res, err := f.m.Update(t.Context(), f.in.Index, UpdateRequest{NextTranslator: &v})
		if err != nil || res.Applied["next_translator"] != v || res.Instance.Config.NextTranslator != v || res.Instance.Translator == nil {
			t.Fatal(err, res)
		}
	}
	f.guest.outcome = "ok"
	if _, _, err := f.boot(false); err != nil {
		t.Fatal(err)
	}
	f.expect("set again", translatorDigitalis, "", false, 0)
	bad := "other"
	if _, err := f.m.Update(t.Context(), f.in.Index, UpdateRequest{NextTranslator: &bad}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatal(err)
	}
}

// Written out, digitalis restarts to take effect and reports what is wrong.
func TestTranslatorExplicit(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "a")
	f.set(`next_translator = "digitalis"`)
	if _, ab, err := f.boot(false); err != nil || !ab.nextRestart || ab.translatorFallback {
		t.Fatal(err, ab)
	}
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
		t.Fatal(err)
	}
	f.expect("explicit", translatorDigitalis, "", false, 0)
	for _, outcome := range []string{"failed mount-lib64", "verify"} {
		f.guest.outcome = outcome
		if _, _, err := f.boot(false); errs.CodeOf(err) != errs.LaunchFailed {
			t.Fatal(outcome, err)
		}
		if readTranslatorState(f.in.Dir).Failed != nil {
			t.Fatal("an explicit choice is tried every time")
		}
	}
}

// Trouble reaching the guest or installing says nothing about the component.
func TestTranslatorTransientTrouble(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "a")
	f.guest.dead = true
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart || len(f.warns) != 1 || f.guest.installs != 0 {
		t.Fatal(err, f.warns)
	}
	if s := readTranslatorState(f.in.Dir); s.Actual != translatorUnknown || s.Reason != whyUnconfirmed || s.Failed != nil {
		t.Fatalf("%+v", s)
	}
	f.guest.dead = false
	f.guest.fail = []string{"ksud module install"}
	for n := 1; n <= translatorMaxStages+2; n++ {
		p, ab, err := f.boot(false)
		if err != nil || ab.nextRestart {
			t.Fatal(n, err)
		}
		if tried := p.component != nil; tried != (n <= translatorMaxStages+1) {
			t.Fatalf("boot %d: asked for Digitalis = %t", n, tried)
		}
	}
	f.guest.fail = nil
	f.guest.disabled = true
	packDigitalis(t, f.m, "b")
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
		t.Fatal(err)
	}
}

func TestTranslatorModuleDisabledByUser(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "a")
	_, _, _ = f.boot(false)
	_, _, _ = f.boot(false)
	f.guest.disabled = true
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart || f.guest.installs != 1 {
		t.Fatal(err, f.guest.installs)
	}
	if s := readTranslatorState(f.in.Dir); s.Reason != whyDisabled || !s.Fallback || s.Failed != nil {
		t.Fatalf("%+v", s)
	}
}

// An instance somebody may be using is checked, never restarted or changed.
func TestTranslatorTakeOver(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "a")
	run := func(mode bootSetup) translatorBoot {
		t.Helper()
		settings := f.m.bootSettings(f.in)
		plan := f.m.planTranslator(f.in, &settings, false, false)
		got, err := f.m.setupTranslator(context.WithValue(t.Context(), translatorPlanKey{}, plan), f.in, mode, false, &progressor{})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := run(setupOwed); got.restart || f.guest.installs != 0 {
		t.Fatal("installed on a boot of somebody else")
	}
	_, _, _ = f.boot(false)
	f.guest.outcome = "verify"
	f.guest.boot(ksu.WindowsDigitalis.Digest)
	before := f.guest.count("")
	if got := run(setupAdopted); got.restart || f.guest.count("") != before || readTranslatorState(f.in.Dir).Failed != nil {
		t.Fatal("an ordinary take-over asked the guest")
	}
	if got := run(setupOwed); got.restart || readTranslatorState(f.in.Dir).Failed == nil {
		t.Fatal("restarted, or did not record the failure for the next cold boot")
	}
}

// The setup's restart and the way back to Google are one cold boot each, and
// a guest that keeps asking ends in an error instead of a loop.
func TestTranslatorRestartBound(t *testing.T) {
	for _, tc := range []struct {
		name  string
		asks  []string // what each boot asks for: setup, google or ""
		boots int
		ok    bool
	}{
		{"none", []string{""}, 1, true},
		{"back to Google", []string{"google", ""}, 2, true},
		{"setup, then back", []string{"setup", "google", ""}, 3, true},
		{"setup twice", []string{"setup", "setup"}, 2, false},
		{"back twice", []string{"google", "google"}, 2, false},
		{"all three", []string{"setup", "google", "google"}, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			noQemuProcesses(t)
			in := nextBootInstance(t, m, CreateRequest{})
			current := host.Process{}
			withVar(t, &qemuScan, func([]int) map[int]host.Process {
				if current.PID == 0 {
					return nil
				}
				return map[int]host.Process{in.Index: current}
			})
			withVar(t, &stopOpsOf, func(*Manager, context.Context, int, host.Process) stopOps {
				return (&stopFake{syncOK: true, onGraceful: func() { current = host.Process{} }}).ops()
			})
			boots := 0
			withVar(t, &startInstanceStep, func(_ *Manager, _ context.Context, _ *avd.Instance, opt StartOptions, _ time.Time) (*StartResult, error) {
				if back := boots > 0 && strings.Contains(strings.Join(tc.asks[:boots], " "), "google"); opt.translatorGoogle != back {
					t.Fatalf("boot %d: forced Google = %t", boots+1, opt.translatorGoogle)
				}
				ask := tc.asks[boots]
				boots++
				current = fakeProcessAt(uint32(4216+8*boots), time.Now())
				return &StartResult{Launched: true, qemu: current, nextRestart: ask != "", translatorFallback: ask == "google"}, nil
			})
			_, err := m.Start(t.Context(), in.Index, StartOptions{NoBridge: true})
			if (err == nil) != tc.ok || boots != tc.boots {
				t.Fatalf("%d boots, %v", boots, err)
			}
		})
	}
}

func TestTranslatorBridgedInstanceStays(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "a")
	f.in.NextBridge = strings.Repeat("a", 64)
	for _, entry := range []string{bridgeProp, stockEntry} {
		settings := f.m.bootSettings(f.in)
		plan := f.m.planTranslator(f.in, &settings, true, false)
		f.guest.entry = entry
		f.m.recordTranslator(t.Context(), f.in, plan, setupLaunched)
		want := translatorBridge
		if entry == stockEntry {
			want = translatorGoogle
		}
		if s := LastTranslatorStatus(f.in.Dir); plan.component != nil || s.Actual != want || s.Fallback {
			t.Fatalf("%+v", s)
		}
	}
	if f.guest.installs != 0 || f.guest.count("modavd_digitalis") != 0 {
		t.Fatal("touched the guest")
	}
}

// The record is copied into problem reports.
func TestTranslatorStateIsSanitized(t *testing.T) {
	dir := t.TempDir()
	if s := LastTranslatorStatus(dir); s.Actual != translatorUnknown {
		t.Fatal(s)
	}
	writeTestFile(t, filepath.Join(dir, translatorStateName), `{"actual":"other","version":"1.0","reason":"E:\\somewhere\\else","detail":"mount-lib64"}`)
	if s := LastTranslatorStatus(dir); s.Actual != translatorUnknown || s.Version != "1.0" || s.Reason != "" || s.Detail != "mount-lib64" {
		t.Fatalf("%+v", s)
	}
	writeTestFile(t, filepath.Join(dir, translatorStateName), "{broken")
	if s := LastTranslatorStatus(dir); s.Actual != translatorUnknown {
		t.Fatal(s)
	}
}
