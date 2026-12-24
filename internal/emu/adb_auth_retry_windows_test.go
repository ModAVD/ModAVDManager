package emu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// newADBAuthRetryManager writes only a temporary root with a minimal Next
// instance. The tests replace every operation that could launch or inspect a
// real process; these fixtures never reach the production root or adb.exe.
func newADBAuthRetryManager(t *testing.T) (*Manager, int) {
	t.Helper()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the Next engine is not available on this host")
	}
	r := &root.Root{Dir: t.TempDir()}
	m := New(r, logx.Nop())
	i := 1
	instDir := avd.Dir(r, i)
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(avd.IniPath(r, i), []byte("path="+instDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := "target=" + spec.TargetAPI + "\nimage.sysdir.1=" + spec.ImageSysdir + "\n" +
		"abi.type=" + spec.GuestABI + "\nhw.cpu.arch=" + spec.GuestArch + "\n"
	if tag := spec.ConfigKeys["tag.id"]; tag != "" {
		cfg += "tag.id=" + tag + "\n"
	}
	if err := os.WriteFile(filepath.Join(instDir, "config.ini"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	meta := fmt.Sprintf(`{"instances":{"%d":{"engine":"%s"}}}`+"\n", i, spec.Kind)
	if err := os.WriteFile(r.MetadataPath(), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	return m, i
}

// fakeADBAuthRetryProcess wires an entirely in-memory qemu identity and stop.
// stopOpsOf replaces the console and guest side effects; qemuScan replaces the
// OS scan. The fake graceful step only clears the in-memory identity.
func fakeADBAuthRetryProcess(t *testing.T, i int, first host.Process) *int {
	t.Helper()
	current := first
	stopCalls := new(int)
	oldScan, oldStop := qemuScan, stopOpsOf
	t.Cleanup(func() { qemuScan, stopOpsOf = oldScan, oldStop })
	qemuScan = func([]int) map[int]host.Process {
		if current.PID == 0 {
			return nil
		}
		return map[int]host.Process{i: current}
	}
	stopOpsOf = func(_ *Manager, _ context.Context, index int, got host.Process) stopOps {
		if index != i || got != first {
			t.Fatalf("Stop tried to end an unowned process: index %d, %+v", index, got)
		}
		(*stopCalls)++
		return (&stopFake{syncOK: true, onGraceful: func() { current = host.Process{} }}).ops()
	}
	return stopCalls
}

// The real startBooted handler, coldRestart, Stop and expect check run here.
// Only the start's expensive first-boot step and the second boot's Start are
// replaced. The candidate has exactly the facts produced by a launch of this
// call (Launched, Waited, a complete process identity and this call's budget).
func TestStartADBAuthRetryColdRestartsOwnedProcessOnce(t *testing.T) {
	m, i := newADBAuthRetryManager(t)
	var logs logx.Collector
	m = m.withLog(logs.Sink())
	first := fakeProcessAt(5101, time.Now().Add(-time.Minute))
	second := fakeProcessAt(5102, time.Now())
	stops := fakeADBAuthRetryProcess(t, i, first)
	oldStart, oldBridge := startInstanceStep, bridgeStart
	t.Cleanup(func() { startInstanceStep, bridgeStart = oldStart, oldBridge })
	startCalls, bridgeCalls := 0, 0
	var seenBudget *adbAuthRetryBudget
	startInstanceStep = func(mm *Manager, ctx context.Context, in *avd.Instance, _ StartOptions, _ time.Time) (*StartResult, error) {
		startCalls++
		seenBudget = adbAuthRetryBudgetFrom(ctx)
		if seenBudget == nil || in.Index != i {
			t.Fatal("Start did not give this top-level call a budget")
		}
		mm.Log.Warnf("first boot warning")
		res := &StartResult{Launched: true, qemu: first}
		candidate := newADBAuthRetryCandidate(ctx, errADBAuthExpired, res, emuboot.Attempt{Waited: true, Process: first})
		if candidate == nil {
			t.Fatal("the freshly launched instance did not qualify for one retry")
		}
		return res, candidate
	}
	var events []Progress
	bridgeStart = func(mm *Manager, ctx context.Context, index int, opt StartOptions) (*StartResult, error) {
		bridgeCalls++
		if index != i || mm.Root != m.Root || adbAuthRetryBudgetFrom(ctx) != seenBudget || !adbAuthRetryWasUsed(ctx) {
			t.Fatal("the cold restart did not share the one-use budget of its own Start")
		}
		opt.Progress(Progress{Step: "boot", Done: 0, Total: progressTotal})
		opt.Progress(Progress{Step: "boot", Done: progressTotal, Total: progressTotal})
		return &StartResult{Launched: true, qemu: second, Warnings: []string{"second boot warning"}}, nil
	}
	res, err := m.Start(t.Context(), i, StartOptions{Progress: func(p Progress) { events = append(events, p) }})
	if err != nil || res == nil || !res.Launched || res.qemu != second {
		t.Fatalf("automatic cold restart did not return the second boot: %+v, %v", res, err)
	}
	if startCalls != 1 || bridgeCalls != 1 || *stops != 1 {
		t.Fatalf("start/bridge/stop calls = %d/%d/%d, want 1/1/1", startCalls, bridgeCalls, *stops)
	}
	retryWarning := fmt.Sprintf(adbAuthRetryWarning, i)
	if !slices.Equal(res.Warnings, []string{"first boot warning", retryWarning, "second boot warning"}) {
		t.Fatalf("warnings = %q, want both boots' warnings around the retry warning", res.Warnings)
	}
	logged := 0
	for _, line := range logs.Messages() {
		if line == retryWarning {
			logged++
		}
	}
	if logged != 1 {
		t.Fatalf("automatic restart warning logged %d times, want once: %q", logged, logs.Messages())
	}
	if res.TotalSeconds <= 0 {
		t.Fatalf("TotalSeconds = %v, want the whole start's time", res.TotalSeconds)
	}
	if len(events) != 2 || events[0].Step != "adb_auth_restart" || events[0].Done != progressBooted || events[1].Done != progressTotal {
		t.Fatalf("retry progress = %+v, want the restart step followed by the nested boot's mapped final progress", events)
	}
	if !strings.Contains(events[0].Message, "正在关机并重新开机一次") || !seenBudget.used.Load() {
		t.Fatalf("missing retry message or consumed budget: %q", events[0].Message)
	}
}

// A caller that passes no progress callback still gets the retry announced in
// the manager log and in the returned result. Progress is only an extra channel.
func TestADBAuthRetryWithoutProgressLogsAndReportsWarning(t *testing.T) {
	m, i := newADBAuthRetryManager(t)
	var logs logx.Collector
	m = m.withLog(logs.Sink())
	first := fakeProcessAt(5107, time.Now().Add(-time.Minute))
	second := fakeProcessAt(5108, time.Now())
	stops := fakeADBAuthRetryProcess(t, i, first)
	oldBridge := bridgeStart
	t.Cleanup(func() { bridgeStart = oldBridge })
	bridgeCalls := 0
	bridgeStart = func(_ *Manager, _ context.Context, index int, opt StartOptions) (*StartResult, error) {
		bridgeCalls++
		if index != i || opt.Progress != nil {
			t.Fatalf("cold restart options = index %d, progress %v; want the caller's nil callback", index, opt.Progress != nil)
		}
		return &StartResult{Launched: true, qemu: second, Warnings: []string{"second boot warning"}}, nil
	}
	ctx := withADBAuthRetryBudget(t.Context())
	res := &StartResult{Launched: true, qemu: first}
	candidate := newADBAuthRetryCandidate(ctx, errADBAuthExpired, res, emuboot.Attempt{Waited: true, Process: first})
	if candidate == nil {
		t.Fatal("the freshly launched instance did not qualify for one retry")
	}
	handled, got, err := m.retryADBAuthAfterBoot(ctx, i, StartOptions{}, candidate)
	if !handled || err != nil || got == nil || !got.Launched || got.qemu != second {
		t.Fatalf("automatic cold restart = handled %v, result %+v, err %v", handled, got, err)
	}
	if bridgeCalls != 1 || *stops != 1 {
		t.Fatalf("bridge/stop calls = %d/%d, want 1/1", bridgeCalls, *stops)
	}
	retryWarning := fmt.Sprintf(adbAuthRetryWarning, i)
	if !slices.Equal(got.Warnings, []string{retryWarning, "second boot warning"}) {
		t.Fatalf("warnings = %q, want the retry warning before the second boot's warnings", got.Warnings)
	}
	logged := 0
	for _, line := range logs.Messages() {
		if line == retryWarning {
			logged++
		}
	}
	if logged != 1 {
		t.Fatalf("automatic restart warning logged %d times without progress, want once: %q", logged, logs.Messages())
	}
}

// The second authorization failure has already spent the same budget. This
// stub produces the final error the real second start returns; the assertion
// is that the wiring neither returns the first advice nor stops the instance again.
func TestStartADBAuthRetryDoesNotRestartTwice(t *testing.T) {
	m, i := newADBAuthRetryManager(t)
	first := fakeProcessAt(5111, time.Now().Add(-time.Minute))
	second := fakeProcessAt(5112, time.Now())
	stops := fakeADBAuthRetryProcess(t, i, first)
	oldStart, oldBridge := startInstanceStep, bridgeStart
	t.Cleanup(func() { startInstanceStep, bridgeStart = oldStart, oldBridge })
	bridgeCalls := 0
	startInstanceStep = func(_ *Manager, ctx context.Context, _ *avd.Instance, _ StartOptions, _ time.Time) (*StartResult, error) {
		res := &StartResult{Launched: true, qemu: first}
		candidate := newADBAuthRetryCandidate(ctx, errADBAuthExpired, res, emuboot.Attempt{Waited: true, Process: first})
		if candidate == nil {
			t.Fatal("the first launch did not qualify")
		}
		return res, candidate
	}
	bridgeStart = func(_ *Manager, ctx context.Context, _ int, _ StartOptions) (*StartResult, error) {
		bridgeCalls++
		if !adbAuthRetryWasUsed(ctx) {
			t.Fatal("the nested start had a fresh budget")
		}
		return &StartResult{Launched: true, qemu: second}, adbAuthErrorAfterRetry(ctx, i, errADBAuthExpired, m.Root.LogsDir())
	}
	res, err := m.Start(t.Context(), i, StartOptions{})
	if res != nil || !errors.Is(err, errADBAuthExpiredAfterRetry) || errs.CodeOf(err) != errs.Timeout {
		t.Fatalf("second authorization failure = %+v, %v; want the final timeout error only", res, err)
	}
	if bridgeCalls != 1 || *stops != 1 {
		t.Fatalf("bridge/stop calls = %d/%d, want 1/1 (no second automatic restart)", bridgeCalls, *stops)
	}
	for _, want := range []string{"已自动关机并重新开机一次", "请手动正常关机并再开一次", "不同的 adbkey"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("final error %q does not contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "多半是模拟器和 adb 用的 adbkey 不是同一份") {
		t.Fatalf("final error still asserts the outdated key mismatch cause: %v", err)
	}
}

// The refused boot never reached its setup, so the boot that repeats it keeps the execution bridge, headless and the
// other choices; only what belongs to the outer Start (the app, the game session) stays out.
func TestADBAuthRetryRepeatsTheSameBoot(t *testing.T) {
	m, i := newADBAuthRetryManager(t)
	first := fakeProcessAt(5201, time.Now().Add(-time.Minute))
	oldStart, oldBridge := startInstanceStep, bridgeStart
	t.Cleanup(func() { startInstanceStep, bridgeStart = oldStart, oldBridge })
	startInstanceStep = func(_ *Manager, ctx context.Context, _ *avd.Instance, _ StartOptions, _ time.Time) (*StartResult, error) {
		res := &StartResult{Launched: true, qemu: first}
		return res, newADBAuthRetryCandidate(ctx, errADBAuthExpired, res, emuboot.Attempt{Waited: true, Process: first})
	}
	var got []StartOptions
	bridgeStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		got = append(got, opt)
		return &StartResult{Launched: true}, nil
	}
	for name, opt := range map[string]StartOptions{
		"headless trial":      {Headless: true, Timeout: time.Minute, kernelSURamdisk: "trial.img", noAutoTrim: true},
		"window, no bridge":   {Window: true, NoBridge: true, prefetchPackage: "org.example"},
		"after a module boot": {Headless: true, nextRestarted: true, translatorGoogle: true},
	} {
		t.Run(name, func(t *testing.T) {
			got = nil
			fakeADBAuthRetryProcess(t, i, first)
			if _, err := m.startBooted(withADBAuthRetryBudget(t.Context()), i, opt); err != nil || len(got) != 1 {
				t.Fatalf("%d boots, %v", len(got), err)
			}
			next := got[0]
			if next.Window != opt.Window || next.Headless != opt.Headless || next.NoBridge != opt.NoBridge || next.Timeout != opt.Timeout ||
				next.kernelSURamdisk != opt.kernelSURamdisk || next.noAutoTrim != opt.noAutoTrim || next.prefetchPackage != opt.prefetchPackage ||
				next.nextRestarted != opt.nextRestarted || next.translatorGoogle != opt.translatorGoogle {
				t.Errorf("the repeated boot lost a choice: got %+v, want %+v", next, opt)
			}
			if next.adbAuthRestart || next.bootTraceReason != "adb-auth-restart" {
				t.Errorf("internal markers of the repeated boot: %+v", next)
			}
		})
	}
	outer := adbAuthRestartOptions(StartOptions{Window: true, Launch: &AppTarget{Package: "org.example"}, Game: true, WaitGame: true})
	if outer.Launch != nil || outer.Game || outer.WaitGame || !outer.Window {
		t.Errorf("the app and the game session belong to the outer Start: %+v", outer)
	}
}
