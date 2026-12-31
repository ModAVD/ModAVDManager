//go:build windows

package emu

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/guesttune"
	"modavd/internal/emu/ksu"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestctl"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
)

const (
	testDigitalisLib    = "system/lib64/libberberis_arm64.so"
	testDigitalisRunner = "system/bin/berberis_program_runner_binfmt_misc_arm64"
	testDigitalisModule = "/data/adb/modules/modavd_digitalis"
	testStockRunner     = "./system/bin/ndk_translation_program_runner_binfmt_misc_arm64"
)

// packDigitalis puts a synthetic component into the package and records it in the package manifest.
func packDigitalis(t *testing.T, m *Manager, build string) string {
	t.Helper()
	dir := ksu.PlayDigitalisDir(m.Root.EngineEmulatorDir())
	manifest := ""
	for _, name := range []string{testDigitalisLib, testDigitalisRunner} {
		writeTestFile(t, filepath.Join(dir, name), build+name)
		manifest += guestpatch.SHA256Hex([]byte(build+name)) + "  " + name + "\n"
	}
	writeTestFile(t, filepath.Join(dir, "SHA256SUMS"), manifest)
	digest := guestpatch.SHA256Hex([]byte(manifest))
	writeTestFile(t, m.Root.ManifestPath(), fmt.Sprintf(`{"components":{"digitalis":{"version":"%s","files":{"sdk/emulator/engine-next/digitalis/SHA256SUMS":{"size":%d,"sha256":"%s"}}}}}`, build, len(manifest), digest))
	return digest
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
	damaged       bool // the installed files, until they are installed again
	starting      bool
	tried         string // the last launch that cleared the marker
	late          bool   // the guest program is missing or too late to clear it
	boots         int
	dead          bool // the probe gets no complete answer
	entry, result string
	requested     string
}

const stockEntry = "libndk_translation.so"

func (g *translatorGuest) boot(digest, previous, try string) {
	g.boots++
	if try != "" && try != g.tried && !g.late {
		g.tried, g.starting = try, false
	}
	if g.pending != nil {
		g.live, g.pending, g.starting, g.damaged = g.pending, nil, false, false
	}
	g.entry, g.result, g.requested = stockEntry, "", digest
	live := g.live["payload/SHA256SUMS"]
	if digest == "" || g.disabled || live == "" || live != digest && live != previous {
		return
	}
	switch {
	case g.starting:
		g.result = "interrupted"
	case g.damaged:
		g.result = "failed payload"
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
		fmt.Fprintf(out, "boot=%d\nentry=%s\n", g.boots, g.entry)
		if g.starting {
			fmt.Fprintln(out, "starting")
		}
		if g.result != "" {
			fmt.Fprintf(out, "result=%d %s\n", g.boots, g.result)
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
	// restarted: this start has already used its restart
	restarted bool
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

// launch is what a cold boot does before Android is up.
func (f *translatorFixture) launch(plan *ksu.TranslatorPlan) {
	f.guest.boot(plan.Digest(), plan.PreviousDigest(), f.m.ksuService().TranslatorTry(f.in, plan))
	f.m.ksuService().TranslatorLaunched(f.in, plan)
}

// boot is one cold boot: the plan, the hook, the after-boot setup and the record.
func (f *translatorFixture) boot(google bool) (*ksu.TranslatorPlan, afterBootResult, error) {
	f.t.Helper()
	f.warns = nil
	settings := f.m.bootSettings(f.in)
	plan := f.m.ksuService().PlanTranslator(f.in, &settings, f.in.NextBridge != "", google)
	plan.Restarted = f.restarted
	f.launch(plan)
	ctx := context.WithValue(f.t.Context(), translatorPlanKey{}, plan)
	ab, err := f.m.afterBoot(ctx, f.in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
	if err == nil && !ab.nextRestart {
		f.m.ksuService().RecordTranslator(ctx, f.in, plan)
	}
	return plan, ab, err
}

// Check the persisted failure independently of the package's private state type.
type translatorRecord struct {
	TranslatorStatus
	Failed *json.RawMessage `json:"failed"`
}

func (f *translatorFixture) record() translatorRecord {
	f.t.Helper()
	var rec translatorRecord
	b, err := os.ReadFile(filepath.Join(f.in.Dir, "modavd-translator.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		f.t.Fatal(err)
	}
	return rec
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

// An impossible explicit choice stops the launch before anything is started.
func TestTranslatorLaunchGuard(t *testing.T) {
	f := newTranslatorFixture(t)
	f.set(`next_translator = "digitalis"`)
	for _, damaged := range []bool{false, true} {
		if damaged {
			packDigitalis(t, f.m, "2.0.0")
			dir := ksu.PlayDigitalisDir(f.m.Root.EngineEmulatorDir())
			writeTestFile(t, filepath.Join(dir, testDigitalisLib), "damaged")
		}
		settings, _ := instsettings.Load(f.in.Dir, nil)
		p := f.m.ksuService().PlanTranslator(f.in, &settings, false, false)
		ctx := context.WithValue(t.Context(), translatorPlanKey{}, p)
		if _, err := f.m.launchPlanFor(ctx, f.in, settings, 4096, false); errs.CodeOf(err) != errs.NotReady {
			t.Fatal(err)
		}
	}
	classic := *f.in
	classic.Engine = ""
	if s := instsettings.Defaults(); f.m.ksuService().PlanTranslator(&classic, &s, false, false) != nil || !s.NDKTablePatch {
		t.Fatal("touched another kind of instance")
	}
}

// The ordinary way in: staged on one boot, used from the next, no boot of its own.
func TestTranslatorDefaultSwitch(t *testing.T) {
	f := newTranslatorFixture(t)
	old := packDigitalis(t, f.m, "2.0.0")
	for k, want := range []struct {
		actual, reason string
	}{{"google", "next_boot"}, {"digitalis", ""}, {"digitalis", ""}} {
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
	f.expect("google", "google", "", false, 0)
	if f.guest.count("echo zygote\n") != 0 && f.guest.installs != 1 {
		t.Fatal("touched the module")
	}
	// A temporary switch to Google did not discard the verified component.
	f.set(`next_translator = "auto"`)
	packDigitalis(t, f.m, "2.1.0")
	for k, version := range []string{"2.0.0", "2.1.0", "2.1.0"} {
		p, ab, err := f.boot(false)
		if err != nil || ab.nextRestart || f.guest.installs != 2 || (p.PreviousDigest() == old) != (k < 2) {
			t.Fatal(k, err, ab, f.guest.installs, p.PreviousDigest())
		}
		s := f.record()
		if s.Actual != "digitalis" || s.Version != version || s.Fallback || s.Failed != nil || (s.Reason == "next_boot") != (k == 0) {
			t.Fatalf("upgrade boot %d: %+v", k, s)
		}
	}
}

func TestTranslatorUpgrade(t *testing.T) {
	for _, scenario := range []string{"interrupted launch", "explicit", "stage failed", "bad library", "bad runner", "previously failed"} {
		t.Run(scenario, func(t *testing.T) {
			f := newTranslatorFixture(t)
			old := packDigitalis(t, f.m, "2.0.0")
			for range 2 {
				if _, _, err := f.boot(false); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "previously failed" {
				f.guest.outcome = "failed mount-lib64"
				for range 3 {
					if _, _, err := f.boot(false); err != nil {
						t.Fatal(err)
					}
				}
				if f.record().Failed == nil {
					t.Fatal("not given up")
				}
				f.guest.outcome = "ok"
			}
			next := packDigitalis(t, f.m, "2.1.0")
			switch scenario {
			case "interrupted launch":
				svc := f.m.ksuService()
				settings := f.m.bootSettings(f.in)
				svc.TranslatorLaunched(f.in, svc.PlanTranslator(f.in, &settings, false, false))
				if f.record().Actual != "unknown" {
					t.Fatal("reported the previous boot as current")
				}
			case "explicit":
				f.set(`next_translator = "digitalis"`)
			case "stage failed":
				f.guest.fail = []string{"ksud module install"}
			case "bad library":
				f.guest.live["payload/"+testDigitalisLib] = "bad"
			case "bad runner":
				f.guest.live["payload/"+testDigitalisRunner] = "bad"
			}
			p, ab, err := f.boot(false)
			s := f.record()
			if err != nil || p.Digest() == "" {
				t.Fatal(p, ab, err)
			}
			switch scenario {
			case "previously failed":
				if p.PreviousDigest() != "" || s.Actual != "google" || ab.nextRestart {
					t.Fatal("retried failed component", p, s)
				}
			case "bad library", "bad runner":
				if !ab.translatorFallback || s.Reason != "verify_failed" || s.Version != "2.0.0" ||
					s.Failed == nil || !strings.Contains(string(*s.Failed), old) {
					t.Fatalf("wrong failure record: %+v", s)
				}
				if _, _, err := f.boot(true); err != nil {
					t.Fatal(err)
				}
			default:
				if p.PreviousDigest() != old || ab.nextRestart || s.Version != "2.0.0" || s.Failed != nil {
					t.Fatalf("first upgrade boot: %+v", s)
				}
				if scenario == "stage failed" {
					f.expect("stage failed", "digitalis", "install_failed", false, 1)
					f.guest.fail = nil
					if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
						t.Fatal(ab, err)
					}
				}
				f.expect("first upgrade boot", "digitalis", "next_boot", false, 0)
				if !strings.Contains(f.record().Text(), "新版 Digitalis") {
					t.Fatal(f.record().Text())
				}
			}
			p, ab, err = f.boot(false)
			if err != nil || ab.nextRestart || p.Digest() != next || f.record().Version != "2.1.0" || f.record().Failed != nil {
				t.Fatal("replacement was not activated", p, ab, err, f.record())
			}
			f.expect("new component", "digitalis", "", false, 0)
		})
	}
}

// A new instance restarts once for KernelSU anyway: the module goes along.
func TestTranslatorSharesSetupRestart(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	f.guest.ksuRestart = true
	if _, ab, err := f.boot(false); err != nil || !ab.nextRestart || ab.translatorFallback || f.guest.installs != 1 {
		t.Fatal(err, ab, f.guest.installs)
	}
	f.guest.ksuRestart = false
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
		t.Fatal(err)
	}
	f.expect("after the shared restart", "digitalis", "", false, 0)
}

// Creating stages the modules and does the first-boot setup in the same boot. The first start then has them active,
// asks for no restart and has nothing to complain about.
func TestCreateGoesOnWithoutRestart(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	i := f.in.Index
	writeNextLauncherAPK(t, f.m)
	writeRegionalReceipts(t, f.m, i)
	s, err := f.m.readRegional(i)
	if err != nil || s.LocaleRequest == nil {
		t.Fatal(s, err)
	}
	f.guest.regionalID = s.LocaleRequest.ID
	f.in.Config.Set("modavd.deviceProfile", avd.DeviceProfiles()[0].ID)
	if err := f.m.creationAttempt().Set(i, creationCreating, "", ""); err != nil {
		t.Fatal(err)
	}
	var warns []string
	f.m.Log = logx.New(lockedSink(func(l logx.Level, msg string) {
		if l == logx.Warn {
			warns = append(warns, msg)
		}
	}))
	f.guest.ksuRestart = true
	_, ab, err := f.boot(false)
	if err != nil || ab.nextRestart || !ab.modulesStaged || !ab.FirstBoot || !f.m.initialized(i) || f.guest.installs != 1 {
		t.Fatal(err, ab, f.guest.installs, warns)
	}
	if s := LastTranslatorStatus(f.in.Dir); *s != (TranslatorStatus{Actual: "google", Reason: "next_boot"}) {
		t.Fatalf("created: %+v", s)
	}
	if f.guest.countExact(nextKernelConsoleQuiet) != 1 || f.guest.count("cmd wifi add-network VirtWifi") != 1 ||
		f.guest.count("org.modavd.net.DataAlerts") != 1 || f.guest.count("org.modavd.regional.Regional") != 1 {
		t.Errorf("a step that only needs root is missing: %q", f.guest.cmds)
	}
	// These look for an active module.
	for _, cmd := range []string{"/proc/$1/root/apex", "nsenter", "/sys/class/net/wlan0", "ro.product.model", "service-$1.ready"} {
		if f.guest.count(cmd) != 0 {
			t.Errorf("create ran %q: %q", cmd, f.guest.cmds)
		}
	}
	for _, msg := range warns {
		if strings.Contains(msg, "机型") || strings.Contains(msg, "linker64") || strings.Contains(msg, "转译") {
			t.Errorf("false alarm: %s", msg)
		}
	}

	if err := f.m.creationAttempt().Set(i, "", "", ""); err != nil {
		t.Fatal(err)
	}
	f.guest.ksuRestart = false
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart || ab.modulesStaged || ab.FirstBoot || f.guest.installs != 1 {
		t.Fatal(err, ab, f.guest.installs)
	}
	f.expect("first start", "digitalis", "", false, 0)
	if b, err := os.ReadFile(filepath.Join(f.in.Dir, "modavd-translator.json")); err != nil || strings.Contains(string(b), "stages") {
		t.Fatalf("still counted as never active: %s, %v", b, err)
	}
}

// The restart stays where create has to see a module work, where a module is not staged yet, without root, and for
// every instance that creating in one boot does not cover.
func TestCreateStillRestarts(t *testing.T) {
	meta := func(f *translatorFixture, key string, value *jsonord.Value) {
		f.t.Helper()
		if err := f.m.Root.UpdateInstanceMeta(f.in.Index, map[string]*jsonord.Value{key: value}); err != nil {
			f.t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		goesOn  bool
		prepare func(f *translatorFixture)
	}{
		{name: "ordinary", goesOn: true},
		{name: "app root waits for the first start", goesOn: true, prepare: func(f *translatorFixture) { f.set("next_app_root = true") }},
		{name: "KernelSU's channel off", prepare: func(f *translatorFixture) { f.set(`next_control = "off"`) }},
		{name: "Digitalis pinned", prepare: func(f *translatorFixture) { f.set(`next_translator = "digitalis"`) }},
		{name: "module still not active after the restart", prepare: func(f *translatorFixture) { f.restarted = true }},
		{name: "su does not work", prepare: func(f *translatorFixture) { f.guest.fail = []string{"su 0 true"} }},
		{name: "translator not checked", prepare: func(f *translatorFixture) { f.guest.dead = true }},
		{name: "Digitalis not installed", prepare: func(f *translatorFixture) {
			f.m.ADB.Exec = func(ctx context.Context, args []string, out, errOut io.Writer) int {
				if f.guest.pushed != nil && strings.Contains(strings.Join(args, " "), "ksud module install") {
					return 1
				}
				return f.guest.exec(ctx, args, out, errOut)
			}
		}},
		{name: "encrypted", prepare: func(f *translatorFixture) {
			meta(f, avd.DataEncryptionKey, jsonord.NewString(avd.DataEncryptionEncrypted))
		}},
		{name: "app root to take back", prepare: func(f *translatorFixture) {
			if err := markAppRoot(f.in, appRootPending); err != nil {
				f.t.Fatal(err)
			}
		}},
		{name: "an ordinary start", prepare: func(f *translatorFixture) {
			if err := f.m.creationAttempt().Set(f.in.Index, "", "", ""); err != nil {
				f.t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTranslatorFixture(t)
			packDigitalis(t, f.m, "2.0.0")
			if err := f.m.creationAttempt().Set(f.in.Index, creationCreating, "", ""); err != nil {
				t.Fatal(err)
			}
			if tc.prepare != nil {
				tc.prepare(f)
			}
			f.guest.ksuRestart = true
			_, ab, err := f.boot(false)
			if err != nil || ab.nextRestart == tc.goesOn || ab.modulesStaged != tc.goesOn || (ab.bootTraceReason == "") != tc.goesOn {
				t.Fatal(err, ab)
			}
		})
	}
	t.Run("app proxy", func(t *testing.T) {
		f := newTranslatorFixture(t)
		settings := f.m.bootSettings(f.in)
		if !f.m.createSingleBoot(f.in, settings) {
			t.Fatal("an ordinary new instance restarts")
		}
		proxy, err := jsonord.Parse([]byte(`{"enabled":true,"server":"http://10.0.2.2:8899","apps":["org.example.test"]}`))
		if err != nil {
			t.Fatal(err)
		}
		meta(f, "appProxy", proxy)
		if f.m.createSingleBoot(f.in, settings) {
			t.Fatal("create would not see the proxy work")
		}
	})
}

// The background network check turns the radios off and on. A create in one boot shuts down too soon for that and
// leaves it to the first start; a URL the user wrote is still saved, and other creates run the check as before.
func TestCreateLeavesNetworkCheckToFirstStart(t *testing.T) {
	for _, tc := range []struct {
		name      string
		created   bool
		encrypted bool
		url       string
		checks    int
	}{
		{name: "create"},
		{name: "create with a URL", url: "https://probe.example.com/204"},
		{name: "encrypted create", encrypted: true, checks: 1},
		{name: "first start", created: true, checks: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTranslatorFixture(t)
			if !tc.created {
				if err := f.m.creationAttempt().Set(f.in.Index, creationCreating, "", ""); err != nil {
					t.Fatal(err)
				}
			}
			if tc.encrypted {
				if err := f.m.Root.UpdateInstanceMeta(f.in.Index, map[string]*jsonord.Value{
					avd.DataEncryptionKey: jsonord.NewString(avd.DataEncryptionEncrypted)}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.url != "" {
				f.set(fmt.Sprintf("captive_portal_https_url = %q", tc.url))
			}
			if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
				t.Fatal(err, ab)
			}
			if n := f.guest.count("modavd-netprobe.sh daemon"); n != tc.checks {
				t.Errorf("%d checks started, want %d", n, tc.checks)
			}
			if n := f.guest.count(guesttune.ReadCaptivePortalHTTPS); (n > 0) != (tc.url != "") {
				t.Errorf("the guest's URL was read %d times", n)
			}
		})
	}
}

func TestTranslatorQuietWithoutComponent(t *testing.T) {
	f := newTranslatorFixture(t)
	for range 2 {
		if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
			t.Fatal(err)
		}
		f.expect("old package", "google", "component_missing", false, 0)
	}
	if f.guest.count("modavd_digitalis") != 0 || f.guest.installs != 0 {
		t.Fatal("touched the guest")
	}
}

// Every kind of failure: this start succeeds on Google with one warning. What can pass is tried again at the next cold
// boot, until it has failed three times in a row; an image that does not fit is not. Other files get another try.
func TestTranslatorAutomaticFallback(t *testing.T) {
	for _, tc := range []struct {
		name, outcome, reason, detail string
		tries                         int // before the component is given up, 0 for never
		restart                       bool
	}{
		{"mount", "failed mount-lib64", "mount_failed", "mount-lib64", 3, false},
		{"image", "unsupported stock-files", "image_unsupported", "stock-files", 1, false},
		{"check after boot", "verify", "verify_failed", "", 3, true},
		{"conflict", "conflict ndk-table-patch", "conflict", "ndk-table-patch", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTranslatorFixture(t)
			packDigitalis(t, f.m, "2.0.0")
			if _, _, err := f.boot(false); err != nil {
				t.Fatal(err)
			}
			f.guest.outcome = tc.outcome
			for n := 1; n <= max(tc.tries, 4); n++ {
				p, ab, err := f.boot(false)
				if tc.tries != 0 && n > tc.tries {
					if err != nil || ab.nextRestart || p.Digest() != "" {
						t.Fatal("tried once too often:", n, err)
					}
					f.expect("same component", "google", tc.reason, true, 0)
					continue
				}
				if err != nil || p.Digest() == "" || ab.nextRestart != tc.restart || ab.translatorFallback != tc.restart || len(f.warns) != 1 {
					t.Fatal(n, err, p.Digest(), ab.nextRestart, f.warns)
				}
				if gaveUp := f.record().Failed != nil; gaveUp != (n == tc.tries) || gaveUp != strings.Contains(f.warns[0], "不再自动重试") {
					t.Fatal(n, gaveUp, f.warns)
				}
				if f.guest.starting {
					t.Fatal("left the marker behind after recording the failure")
				}
				if tc.restart {
					if p, ab, err := f.boot(true); err != nil || ab.nextRestart || p.Digest() != "" {
						t.Fatal(err, ab)
					}
					f.expect("restart", "google", tc.reason, true, 0)
				} else if s := LastTranslatorStatus(f.in.Dir); s.Actual != "google" || !s.Fallback || s.Reason != tc.reason || s.Detail != tc.detail {
					t.Fatalf("%+v", s)
				}
			}
			if tc.tries == 0 {
				return
			}
			f.guest.outcome = "ok"
			packDigitalis(t, f.m, "2.1.0")
			for range 2 {
				if _, _, err := f.boot(false); err != nil {
					t.Fatal(err)
				}
			}
			f.expect("new component", "digitalis", "", false, 0)
			if f.record().Failed != nil {
				t.Fatal("kept an old failure after a verified boot")
			}
		})
	}
}

// Three failures count only without a verified boot between them, whatever kind they are.
func TestTranslatorFailuresInARow(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	_, _, _ = f.boot(false)
	for _, outcome := range []string{"failed stage", "failed binfmt", "ok", "failed stage", "failed stage", "ok"} {
		f.guest.outcome = outcome
		if _, _, err := f.boot(false); err != nil || f.record().Failed != nil {
			t.Fatal(outcome, err, "given up")
		}
	}
	f.expect("verified", "digitalis", "", false, 0)
	f.guest.outcome = "failed stage"
	_, _, _ = f.boot(false)
	f.hang()
	f.hang()
	if _, _, err := f.boot(false); err != nil || f.record().Actual != "google" || f.record().Failed == nil {
		t.Fatalf("%v %+v", err, f.record())
	}
}

// A start that takes over a boot looks at the same failure again.
func TestTranslatorFailureTakenOver(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	_, _, _ = f.boot(false)
	f.guest.outcome = "failed mount-lib64"
	p, _, _ := f.boot(false)
	for n := 1; n <= 4; n++ {
		if _, err := f.m.setupTranslator(context.WithValue(t.Context(), translatorPlanKey{}, p), f.in, setupOwed, false, &progressor{}); err != nil || f.record().Failed != nil {
			t.Fatal(n, err, "counted one boot more than once")
		}
	}
}

// Damaged files in the guest: they are installed again, and the next cold boot has Digitalis back.
func TestTranslatorRepairsGuestFiles(t *testing.T) {
	for _, set := range []string{"auto", "digitalis"} {
		t.Run(set, func(t *testing.T) {
			f := newTranslatorFixture(t)
			packDigitalis(t, f.m, "2.0.0")
			f.set(fmt.Sprintf("next_translator = %q", set))
			_, _, _ = f.boot(false)
			_, _, _ = f.boot(false)
			pinned := set == "digitalis"
			f.guest.damaged = true
			_, ab, err := f.boot(false)
			if err != nil || f.guest.installs != 2 || ab.nextRestart != pinned || ab.translatorFallback || len(f.warns) == 1 == pinned {
				t.Fatal(err, f.guest.installs, ab, f.warns)
			}
			if s := f.record(); s.Actual != "google" || s.Reason != "files_damaged" || !s.Fallback || s.Failed != nil {
				t.Fatalf("%+v", s)
			}
			if _, ab, err := f.boot(false); err != nil || ab.nextRestart || f.guest.installs != 2 {
				t.Fatal(err, ab, f.guest.installs)
			}
			f.expect("repaired", "digitalis", "", false, 0)
		})
	}
	// A boot that another start has launched is not changed, only counted.
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	_, _, _ = f.boot(false)
	_, _, _ = f.boot(false)
	f.guest.damaged = true
	settings := f.m.bootSettings(f.in)
	plan := f.m.ksuService().PlanTranslator(f.in, &settings, false, false)
	f.launch(plan)
	if _, err := f.m.setupTranslator(context.WithValue(t.Context(), translatorPlanKey{}, plan), f.in, setupOwed, false, &progressor{}); err != nil || f.guest.installs != 1 || f.record().Reason != "files_damaged" {
		t.Fatal(err, f.guest.installs, f.record())
	}
	// A disk that damages them again each time ends it.
	for n := 2; n <= 3; n++ {
		f.guest.damaged = true
		if _, _, err := f.boot(false); err != nil || (f.record().Failed != nil) != (n == 3) || f.guest.installs != 2 {
			t.Fatal(n, err, f.guest.installs, f.record())
		}
		f.guest.pending = nil
	}
}

// hang is a boot with Digitalis that never finishes, whoever ended it.
func (f *translatorFixture) hang() {
	f.t.Helper()
	settings := f.m.bootSettings(f.in)
	plan := f.m.ksuService().PlanTranslator(f.in, &settings, false, false)
	if plan.Digest() == "" {
		f.t.Fatal("did not ask for Digitalis")
	}
	outcome := f.guest.outcome
	f.guest.outcome = "hang"
	f.launch(plan)
	f.guest.outcome = outcome
}

// Stopping an instance while it starts looks in the guest like a boot Digitalis hung. The next boot has Digitalis all
// the same; only three in a row, without a verified boot between them, rule the component out.
func TestTranslatorCutShort(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	_, _, _ = f.boot(false)
	for _, hangs := range []int{1, 2, 2, 1} {
		for range hangs {
			f.hang()
		}
		if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
			t.Fatal(hangs, err, ab)
		}
		f.expect(fmt.Sprint("after ", hangs), "digitalis", "", false, 0)
	}
	for range 3 {
		f.hang()
	}
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart || f.guest.starting || len(f.warns) != 1 {
		t.Fatal(err, ab, f.guest.starting, f.warns)
	}
	if s := f.record(); s.Actual != "google" || s.Reason != "boot_unfinished" || !s.Fallback || s.Failed == nil {
		t.Fatalf("%+v", s)
	}
	if p, _, err := f.boot(false); err != nil || p.Digest() != "" {
		t.Fatal("tried a component that hangs every boot:", err)
	}
	v := "auto"
	if _, err := f.m.Update(t.Context(), f.in.Index, UpdateRequest{NextTranslator: &v}); err != nil {
		t.Fatal(err)
	}
	f.hang()
	if _, _, err := f.boot(false); err != nil {
		t.Fatal(err)
	}
	f.expect("chosen again", "digitalis", "", false, 0)
}

// Android that does not come up in time speaks against Digitalis: each such boot is followed by one on Google. So is
// any unfinished boot when the guest program does not clear the marker.
func TestTranslatorCutShortKeepsGoogle(t *testing.T) {
	for _, late := range []bool{false, true} {
		f := newTranslatorFixture(t)
		packDigitalis(t, f.m, "2.0.0")
		f.guest.late = late
		_, _, _ = f.boot(false)
		for n := 1; n <= 3; n++ {
			f.hang()
			if !late {
				f.m.ksuService().TranslatorTimedOut(f.in)
			}
			_, ab, err := f.boot(false)
			if err != nil || ab.nextRestart || f.guest.starting || len(f.warns) != 1 {
				t.Fatal(late, n, err, ab.nextRestart, f.guest.starting, f.warns)
			}
			if s := f.record(); s.Actual != "google" || s.Reason != "boot_unfinished" || !s.Fallback || (s.Failed != nil) != (n == 3) {
				t.Fatalf("%t %d: %+v", late, n, s)
			}
		}
		if p, _, err := f.boot(false); err != nil || p.Digest() != "" {
			t.Fatal(late, "tried a component that hangs every boot:", err)
		}
		v := "auto"
		if _, err := f.m.Update(t.Context(), f.in.Index, UpdateRequest{NextTranslator: &v}); err != nil {
			t.Fatal(err)
		}
		f.hang()
		if !late {
			f.m.ksuService().TranslatorTimedOut(f.in)
		}
		for _, actual := range []string{"google", "digitalis"} {
			if _, _, err := f.boot(false); err != nil || f.record().Actual != actual {
				t.Fatal(late, err, f.record())
			}
		}
	}
}

// The try reaches the engine's command line, unless the guest program is switched off.
func TestLaunchTriesDigitalisAgain(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	withVar(t, &launchRamdisk, func(*Manager, string) (string, error) { return "ksu.img", nil })
	for _, control := range []string{"on", "off"} {
		settings := f.m.bootSettings(f.in)
		settings.NextControl = control
		p := f.m.ksuService().PlanTranslator(f.in, &settings, false, false)
		plan, err := f.m.launchPlanFor(context.WithValue(t.Context(), translatorPlanKey{}, p), f.in, settings, 3072, false)
		if errs.CodeOf(err) == errs.Busy {
			t.Skipf("test ports in use: %v", err)
		}
		if err != nil {
			t.Fatal(err)
		}
		line := strings.Join(plan.args, " ")
		if !strings.Contains(line, p.Digest()) || strings.Contains(line, guestctl.DigitalisTryArg) != (control == "on") {
			t.Errorf("next_control %s: %s", control, line)
		}
	}
}

// A start that waits in vain for Android records it, so the next one runs Google.
func TestStartRecordsTranslatorTimeout(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	t.Setenv(fakeAdbEnv, "") // else the processes below are adb clients and end at once
	launcher, _ := startSleeper(t)
	q, _ := startSleeper(t)
	launched := false
	withVar(t, &startFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, launched, nil })
	withVar(t, &waitBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) { return false, true })
	withVar(t, &spawnBootProcess, func(exe string, _ []string, _ host.StartOptions) (host.Process, error) {
		if exe == launcherExe(f.m.Root, engine.Next) {
			launched = true
			return launcher, nil
		}
		return host.Process{}, nil
	})
	try := ""
	withVar(t, &startPrepareLaunch, func(m *Manager, ctx context.Context, in *avd.Instance, _ instsettings.Settings, _ bool, _ ...string) (*launchPlan, error) {
		try = m.ksuService().TranslatorTry(in, translatorPlanOf(ctx))
		return &launchPlan{engine: engine.Next, args: []string{"-no-window"}, logPath: filepath.Join(m.Root.LogsDir(), "launch.log")}, nil
	})
	if _, err := f.m.Start(t.Context(), f.in.Index, StartOptions{NoBridge: true, Timeout: time.Second}); errs.CodeOf(err) != errs.Timeout {
		t.Fatal(err)
	}
	settings := f.m.bootSettings(f.in)
	plan := f.m.ksuService().PlanTranslator(f.in, &settings, false, false)
	if try == "" || plan.Digest() == "" || f.m.ksuService().TranslatorTry(f.in, plan) != "" {
		t.Fatalf("first %q, then %q", try, f.m.ksuService().TranslatorTry(f.in, plan))
	}
}

// Without the record nothing counts the tries: the guest's marker stays in force.
func TestTranslatorTryNeedsRecord(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	settings := f.m.bootSettings(f.in)
	plan := f.m.ksuService().PlanTranslator(f.in, &settings, false, false)
	if f.m.ksuService().TranslatorTry(f.in, plan) == "" {
		t.Fatal("no try")
	}
	path := filepath.Join(f.in.Dir, "modavd-translator.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(path, "in the way"), "")
	if try := f.m.ksuService().TranslatorTry(f.in, plan); try != "" {
		t.Fatal(try)
	}
}

// One unfinished boot counts once, however many starts take over the boot after it.
func TestTranslatorCutShortTakenOver(t *testing.T) {
	for _, set := range []string{"auto", "digitalis"} {
		f := newTranslatorFixture(t)
		packDigitalis(t, f.m, "2.0.0")
		f.set(fmt.Sprintf("next_translator = %q", set))
		_, _, _ = f.boot(false)
		_, _, _ = f.boot(false)
		f.guest.late = true
		f.hang()
		settings := f.m.bootSettings(f.in)
		plan := f.m.ksuService().PlanTranslator(f.in, &settings, false, false)
		f.launch(plan)
		for n := 1; n <= 4; n++ {
			got, err := f.m.setupTranslator(context.WithValue(t.Context(), translatorPlanKey{}, plan), f.in, setupOwed, false, &progressor{})
			if err != nil || got.Restart || f.guest.starting || f.record().Failed != nil {
				t.Fatal(set, n, err, got, f.guest.starting)
			}
		}
		if p, _, err := f.boot(false); err != nil || p.Digest() == "" {
			t.Fatal(set, err)
		}
		f.expect(set, "digitalis", "", false, 0)
	}
}

// Digitalis brings Android down and the guest comes back up by itself, inside the same QEMU and on Google. A start
// restarts for that once, then names Digitalis and not the KernelSU setup.
func TestTranslatorCutShortTwiceInOneStart(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	f.set(`next_translator = "digitalis"`)
	_, _, _ = f.boot(false)
	_, _, _ = f.boot(false)
	current := host.Process{}
	withVar(t, &qemuScan, func([]int) map[int]host.Process {
		if current.PID == 0 {
			return nil
		}
		return map[int]host.Process{f.in.Index: current}
	})
	withVar(t, &stopOpsOf, func(*Manager, context.Context, int, host.Process) stopOps {
		return (&stopFake{syncOK: true, onGraceful: func() { current = host.Process{} }}).ops()
	})
	f.guest.outcome = "hang"
	boots := 0
	withVar(t, &startInstanceStep, func(_ *Manager, ctx context.Context, _ *avd.Instance, opt StartOptions, _ time.Time) (*StartResult, error) {
		boots++
		current = fakeProcessAt(uint32(4216+8*boots), time.Now())
		settings := f.m.bootSettings(f.in)
		plan := f.m.ksuService().PlanTranslator(f.in, &settings, false, opt.translatorGoogle)
		plan.Restarted = opt.nextRestarted
		f.launch(plan)
		f.guest.boot(plan.Digest(), plan.PreviousDigest(), f.guest.tried)
		ab, err := f.m.afterBoot(context.WithValue(ctx, translatorPlanKey{}, plan), f.in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
		return &StartResult{Launched: true, qemu: current, nextRestart: ab.nextRestart, translatorFallback: ab.translatorFallback}, err
	})
	_, err := f.m.Start(t.Context(), f.in.Index, StartOptions{NoBridge: true})
	if boots != 2 || errs.CodeOf(err) != errs.LaunchFailed || !strings.Contains(fmt.Sprint(err), "Digitalis") || f.guest.starting {
		t.Fatalf("%d boots, %v", boots, err)
	}
}

// Older managers left instances on Google for good after a single miss.
func TestTranslatorOldRecord(t *testing.T) {
	f := newTranslatorFixture(t)
	digest := packDigitalis(t, f.m, "2.0.0")
	_, _, _ = f.boot(false)
	for _, reason := range []string{"image_unsupported", "mount_failed", "verify_failed", "boot_unfinished"} {
		writeTestFile(t, filepath.Join(f.in.Dir, "modavd-translator.json"),
			fmt.Sprintf(`{"actual":"google","fallback":true,"reason":%q,"failed":{"component":%q,"reason":%q}}`, reason, digest, reason))
		if p, _, err := f.boot(false); err != nil || (p.Digest() == "") != (reason == "image_unsupported") {
			t.Fatal(reason, err, p.Digest())
		}
	}
	f.expect("old record", "digitalis", "", false, 0)
}

// Pinned, Digitalis runs in every boot; only a component that keeps hanging fails a start.
func TestTranslatorCutShortExplicit(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	f.set(`next_translator = "digitalis"`)
	_, _, _ = f.boot(false)
	for _, hangs := range []int{1, 2} {
		for range hangs {
			f.hang()
			f.m.ksuService().TranslatorTimedOut(f.in)
		}
		if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
			t.Fatal(hangs, err, ab)
		}
		f.expect(fmt.Sprint("after ", hangs), "digitalis", "", false, 0)
	}
	for n := 1; n <= 4; n++ {
		f.hang()
		if n < 3 {
			continue
		}
		if _, ab, err := f.boot(false); errs.CodeOf(err) != errs.LaunchFailed || ab.nextRestart || f.guest.starting || f.record().Failed != nil {
			t.Fatal(n, err, ab.nextRestart, f.guest.starting)
		}
	}
	if _, _, err := f.boot(false); err != nil {
		t.Fatal(err)
	}
	f.expect("tried again", "digitalis", "", false, 0)
	// The guest program did not clear the marker: Digitalis is back in the same start.
	f.guest.late = true
	f.hang()
	if _, ab, err := f.boot(false); err != nil || !ab.nextRestart || ab.translatorFallback || f.guest.starting || len(f.warns) != 0 {
		t.Fatal(err, ab, f.warns)
	}
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
		t.Fatal(err, ab)
	}
	f.expect("restarted", "digitalis", "", false, 0)
}

// Choosing again is the way to retry the same files.
func TestTranslatorSetAgainRetries(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	_, _, _ = f.boot(false)
	f.guest.outcome = "failed mount-lib64"
	for range 3 {
		_, _, _ = f.boot(false)
	}
	if p, _, _ := f.boot(false); p.Digest() != "" {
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
	f.expect("set again", "digitalis", "", false, 0)
	bad := "other"
	if _, err := f.m.Update(t.Context(), f.in.Index, UpdateRequest{NextTranslator: &bad}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatal(err)
	}
}

// Written out, digitalis restarts to take effect and reports what is wrong.
func TestTranslatorExplicit(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	f.set(`next_translator = "digitalis"`)
	if _, ab, err := f.boot(false); err != nil || !ab.nextRestart || ab.translatorFallback {
		t.Fatal(err, ab)
	}
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
		t.Fatal(err)
	}
	f.expect("explicit", "digitalis", "", false, 0)
	for _, outcome := range []string{"failed mount-lib64", "verify"} {
		f.guest.outcome = outcome
		if _, _, err := f.boot(false); errs.CodeOf(err) != errs.LaunchFailed {
			t.Fatal(outcome, err)
		}
		if f.record().Failed != nil {
			t.Fatal("an explicit choice is tried every time")
		}
	}
}

// Trouble reaching the guest or installing says nothing about the component.
func TestTranslatorTransientTrouble(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	f.guest.dead = true
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart || len(f.warns) != 1 || f.guest.installs != 0 {
		t.Fatal(err, f.warns)
	}
	if s := f.record(); s.Actual != "unknown" || s.Reason != "unconfirmed" || s.Failed != nil {
		t.Fatalf("%+v", s)
	}
	f.guest.dead = false
	f.guest.fail = []string{"ksud module install"}
	const translatorMaxStages = 3
	for n := 1; n <= translatorMaxStages+2; n++ {
		p, ab, err := f.boot(false)
		if err != nil || ab.nextRestart {
			t.Fatal(n, err)
		}
		if tried := p.Digest() != ""; tried != (n <= translatorMaxStages+1) {
			t.Fatalf("boot %d: asked for Digitalis = %t", n, tried)
		}
	}
	f.guest.fail = nil
	f.guest.disabled = true
	packDigitalis(t, f.m, "2.1.0")
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart {
		t.Fatal(err)
	}
}

func TestTranslatorModuleDisabledByUser(t *testing.T) {
	f := newTranslatorFixture(t)
	packDigitalis(t, f.m, "2.0.0")
	_, _, _ = f.boot(false)
	_, _, _ = f.boot(false)
	f.guest.disabled = true
	if _, ab, err := f.boot(false); err != nil || ab.nextRestart || f.guest.installs != 1 {
		t.Fatal(err, f.guest.installs)
	}
	if s := f.record(); s.Reason != "module_disabled" || !s.Fallback || s.Failed != nil {
		t.Fatalf("%+v", s)
	}
}

// An instance somebody may be using is checked, never restarted or changed.
func TestTranslatorTakeOver(t *testing.T) {
	f := newTranslatorFixture(t)
	digest := packDigitalis(t, f.m, "2.0.0")
	run := func(mode bootSetup) ksu.TranslatorBoot {
		t.Helper()
		settings := f.m.bootSettings(f.in)
		plan := f.m.ksuService().PlanTranslator(f.in, &settings, false, false)
		got, err := f.m.setupTranslator(context.WithValue(t.Context(), translatorPlanKey{}, plan), f.in, mode, false, &progressor{})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := run(setupOwed); got.Restart || f.guest.installs != 0 {
		t.Fatal("installed on a boot of somebody else")
	}
	_, _, _ = f.boot(false)
	f.guest.outcome = "verify"
	f.guest.boot(digest, "", "")
	before := f.guest.count("")
	if got := run(setupAdopted); got.Restart || f.guest.count("") != before || f.record().Failed != nil {
		t.Fatal("an ordinary take-over asked the guest")
	}
	if got := run(setupOwed); got.Restart || f.record().Reason != "verify_failed" {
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
	packDigitalis(t, f.m, "2.0.0")
	f.in.NextBridge = strings.Repeat("a", 64)
	for _, entry := range []string{bridgeProp, stockEntry} {
		settings := f.m.bootSettings(f.in)
		plan := f.m.ksuService().PlanTranslator(f.in, &settings, true, false)
		f.guest.entry = entry
		f.m.ksuService().RecordTranslator(t.Context(), f.in, plan)
		want := "execution_bridge"
		if entry == stockEntry {
			want = "google"
		}
		if s := LastTranslatorStatus(f.in.Dir); plan.Digest() != "" || s.Actual != want || s.Fallback {
			t.Fatalf("%+v", s)
		}
	}
	if f.guest.installs != 0 || f.guest.count("modavd_digitalis") != 0 {
		t.Fatal("touched the guest")
	}
}

func TestTranslatorCustomComponent(t *testing.T) {
	for _, tc := range []struct{ name, manifest string }{
		{"missing", ""}, {"invalid", "{"}, {"absent", `{"components":{}}`}, {"mismatch", "mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTranslatorFixture(t)
			digest := packDigitalis(t, f.m, "2.0.0")
			path := f.m.Root.ManifestPath()
			switch tc.manifest {
			case "":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "mismatch":
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, path, strings.Replace(string(data), digest, strings.Repeat("0", 64), 1))
			default:
				writeTestFile(t, path, tc.manifest)
			}
			f.set(`next_translator = "auto"`)
			p, ab, err := f.boot(false)
			if err != nil || ab.nextRestart || p.Digest() != "" || f.record().Failed != nil || f.guest.installs != 0 {
				t.Fatal(err, p, f.record())
			}
			f.expect("unverified", "google", "component_invalid", true, 1)
			f.set(`next_translator = "digitalis"`)
			for range 2 {
				p, _, err = f.boot(false)
				if err != nil || p.Digest() != digest || len(f.warns) != 1 || !strings.Contains(f.warns[0], "用的不是随包的 Digitalis") {
					t.Fatal(err, p, f.warns)
				}
			}
			if s := f.record(); s.Actual != "digitalis" || s.Version != "custom" || s.Failed != nil {
				t.Fatal(s)
			}
		})
	}
}
