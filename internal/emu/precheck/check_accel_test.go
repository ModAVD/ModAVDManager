//go:build windows

package precheck

// The acceleration probe with the real outputs in ref\accel-real-output.txt:
// the classic launcher prints its welcome banner and an ERROR line, the new
// engine's emulator-check.exe prints a framed answer. The probe command comes
// from the engine spec; the tests run a stand-in process, never the launcher.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

const accelBanner = `WARNING | On windows boot animation slows down boot time significantly. It has been disabled by default. If you really want to see boot animation, you can pass -boot-anim to the command line.
                           Welcome to goldfish
         _/\_              The android emulator
    ~><>><((((o>  [BETA]   Version: 37.1.11-redacted
         \/\/              Platform: windows (x86_64), opt
                           Copyright 2026 The Android Open Source Project
                           ----------------------------------------------
                           DISCLAIMER: This is a beta release. Features are
                           feature-complete and stabilizing, but may still
                           contain bugs or not work exactly as expected.`

// The three outputs of ref\accel-real-output.txt, without the "== ... ==" and
// rc lines.
var (
	// emulator.exe -accel-check (r4)
	accelClassicMissingCLI = accelBanner + "\n" +
		`ERROR   | Android CLI launcher binary is missing at 'E:\private\tmp\next-mgr-test\engine-r4\emulator\bin\android.exe'. Reinstall the Android Emulator package, or pass '-no-window' to run in headless mode.`
	// emulator.exe -no-window -accel-check (r4)
	accelClassicUnknownOption = accelBanner + "\n" +
		"ERROR   | unknown option: -accel-check (please use -help for a list of valid options)\n" +
		`ERROR   | No AVD specified. Use '@foo' or '-avd foo' to launch a virtual device named 'foo'`
	// emulator-check.exe accel (r4)
	accelNextOK = "accel:\n0\nWHPX (10.0.26200) is installed and usable.\naccel\n"
)

// TestAccelRealOutputs: the new engine's framed success passes; an unframed
// banner is cut to its ERROR lines; a framed non-zero code fails with its
// explanation.
func TestAccelRealOutputs(t *testing.T) {
	res := parseAccelProbe(0, accelNextOK, true)
	if !res.OK {
		t.Fatalf("emulator-check accel success: %+v", res)
	}
	if got := accelSummary(res.Detail); got != "WHPX (10.0.26200) is installed and usable." {
		t.Fatalf("summary = %q", got)
	}
	if got := accelItem(res, accelSummary(res.Detail)).Reason; got != "可用（WHPX 10.0.26200）" {
		t.Fatalf("ok reason = %q", got)
	}

	for name, out := range map[string]string{
		"missing android.exe": accelClassicMissingCLI,
		"unknown option":      accelClassicUnknownOption,
	} {
		res := parseAccelProbe(1, out, false)
		if res.OK {
			t.Fatalf("%s: exit 1 counted as OK", name)
		}
		it := accelItem(res, accelSummary(res.Detail))
		if it.Cause != CauseNoVirtualization {
			t.Errorf("%s: cause = %q", name, it.Cause)
		}
		if strings.Contains(it.Reason, "Welcome to goldfish") || strings.Contains(it.Reason, "DISCLAIMER") {
			t.Errorf("%s: the banner is still in the reason: %q", name, it.Reason)
		}
		if strings.Contains(it.Reason, "ERROR") || !strings.Contains(res.Detail, "ERROR") {
			t.Errorf("%s: diagnostic ERROR leaked into public reason: %q", name, it.Reason)
		}
		if n := len([]rune(it.Reason)); n > accelSummaryLimit+100 {
			t.Errorf("%s: the reason is %d runes", name, n)
		}
	}

	// The second real failure has two ERROR lines; both are kept.
	if got := accelFailureSummary(accelClassicUnknownOption, ""); !strings.Contains(got, "unknown option") ||
		!strings.Contains(got, "No AVD specified") {
		t.Errorf("two ERROR lines = %q", got)
	}

	// A framed non-zero code fails even when the text says usable, and keeps
	// the explanation line.
	bad := "accel:\n-8\nWHPX is not installed\nPlease enable it\naccel\n"
	res = parseAccelProbe(0, bad, true)
	if res.OK {
		t.Fatal("frame code -8 with exit 0 counted as OK")
	}
	if got := accelItem(res, accelSummary(res.Detail)); got.OK == nil || *got.OK ||
		strings.Contains(got.Reason, "WHPX is not installed") || !strings.Contains(res.Detail, "WHPX is not installed") {
		t.Fatalf("failed item = %+v", got)
	}
	// Without the framed-code rule (the classic reading) the same output stays
	// as it was.
	if res := parseAccelProbe(0, bad, false); res.OK {
		t.Fatal("classic reading changed")
	}

	// No frame and no ERROR line: the last non-empty line.
	if got := accelFailureSummary("banner\nlast line\n\n", "banner last line"); got != "last line" {
		t.Errorf("fallback = %q", got)
	}
	// A long ERROR line is cut to the limit (plus the ellipsis).
	long := "ERROR | " + strings.Repeat("x", 500)
	if got := accelFailureSummary(long, long); len([]rune(got)) != accelSummaryLimit+1 || !strings.HasSuffix(got, "…") {
		t.Errorf("long line: %d runes, %q", len([]rune(got)), got)
	}
}

// TestEmulatorItemNextMarkerProblem: a marker problem is said as such, with
// the package advice, not as a generic unsupported emulator.
func TestEmulatorItemNextMarkerProblem(t *testing.T) {
	for _, state := range []root.EngineSelfBuiltState{root.EngineMarkerMissing, root.EngineMarkerInvalid, root.EngineMarkerMismatch} {
		it := emulatorItem(EmulatorFacts{Present: true, Next: true, Version: "37.9.9", NotSelfBlt: state.CheckProblem()})
		if it.OK == nil || *it.OK || !strings.Contains(it.Reason, state.CheckProblem()) || it.Advice != root.NextPackageAdvice {
			t.Errorf("%s: %+v", state, it)
		}
	}
}

// TestAccelProbeCommand: each engine runs the probe its spec names - the
// classic launcher with -accel-check, the new engine's emulator-check.exe with
// accel - and a non-zero exit fails.
func TestAccelProbeCommand(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	c := &Checker{Root: r}
	sdk := r.RuntimeSDK()
	for _, p := range []string{
		filepath.Join(sdk, "emulator", "emulator.exe"),
		filepath.Join(sdk, "emulator", root.NextEngineDir, root.NextEngineLauncher),
		filepath.Join(sdk, "emulator", root.NextEngineDir, root.NextEngineCheck),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	saved := accelCommandContext
	t.Cleanup(func() { accelCommandContext = saved })
	var gotExe string
	var gotArgs []string
	standIn := func(out string, code int) {
		t.Helper()
		t.Setenv("MODAVD_ACCEL_HELPER", "1")
		t.Setenv("MODAVD_ACCEL_OUT", out)
		t.Setenv("MODAVD_ACCEL_CODE", strconv.Itoa(code))
		accelCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
			gotExe, gotArgs = name, args
			return exec.Command(os.Args[0], "-test.run=^TestAccelHelperProcess$")
		}
	}

	standIn(accelNextOK, 0)
	it := c.accelerationItem(context.Background(), false, engine.Next)
	if it.OK == nil || !*it.OK {
		t.Fatalf("next probe = %+v", it)
	}
	if !strings.HasSuffix(gotExe, root.NextEngineCheck) || !strings.EqualFold(filepath.Base(gotExe), root.NextEngineCheck) {
		t.Errorf("next probe exe = %q, want %s", gotExe, root.NextEngineCheck)
	}
	if strings.Join(gotArgs, " ") != "accel" {
		t.Errorf("next probe args = %v", gotArgs)
	}

	standIn(accelClassicMissingCLI, 1)
	it = c.accelerationItem(context.Background(), false, engine.Classic)
	if it.OK == nil || *it.OK {
		t.Fatalf("classic failure = %+v", it)
	}
	if filepath.Base(gotExe) != "emulator.exe" || strings.Join(gotArgs, " ") != "-accel-check" {
		t.Errorf("classic probe = %q %v", gotExe, gotArgs)
	}

	// The probe's exit code alone fails it, even with the success text.
	standIn(accelNextOK, 1)
	if it := c.accelerationItem(context.Background(), false, engine.Next); it.OK == nil || *it.OK {
		t.Fatalf("next exit 1 = %+v", it)
	}

	// A missing emulator-check.exe is an incomplete package, not a
	// hardware virtualization failure.
	if err := os.Remove(filepath.Join(sdk, "emulator", root.NextEngineDir, root.NextEngineCheck)); err != nil {
		t.Fatal(err)
	}
	it = c.accelerationItem(context.Background(), false, engine.Next)
	if it.OK == nil || *it.OK || !strings.Contains(it.Reason, "新引擎缺少检查硬件虚拟化所需的组件") {
		t.Fatalf("missing probe = %+v", it)
	}
}

// TestAccelHelperProcess is the stand-in probe: it prints the output the parent
// test put in its environment and exits with its code.
func TestAccelHelperProcess(t *testing.T) {
	if os.Getenv("MODAVD_ACCEL_HELPER") != "1" {
		return
	}
	fmt.Print(os.Getenv("MODAVD_ACCEL_OUT"))
	code, _ := strconv.Atoi(os.Getenv("MODAVD_ACCEL_CODE"))
	os.Exit(code)
}
