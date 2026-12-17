//go:build windows

package emu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
)

func b6Manager(t *testing.T) (*Manager, int) {
	t.Helper()
	m, _ := opsTestManager(t)
	const i = 3
	if err := os.MkdirAll(avd.Dir(m.Root, i), 0700); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		avd.IniPath(m.Root, i):    "avd.ini.encoding=UTF-8\n",
		avd.ConfigPath(m.Root, i): "image.sysdir.1=system-images/android-37.0/google_apis_playstore/x86_64/\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Root.EditInstanceMeta(i, func(o *jsonord.Obj) error {
		o.Set("engine", jsonord.NewString("next"))
		o.Set(avd.BridgeKey, jsonord.NewBool(true)) // classic metadata must not confer consent
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	oldStart, oldFind := bridgeStart, bridgeFindQemu
	t.Cleanup(func() { bridgeStart, bridgeFindQemu = oldStart, oldFind })
	bridgeFindQemu = func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil }
	bridgeStart = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		t.Fatal("unexpected boot")
		return nil, nil
	}
	return m, i
}

func TestB6ControlDefaultsAndRecovery(t *testing.T) {
	m, i := b6Manager(t)
	ctx := context.Background()
	in, err := m.instance(i)
	if err != nil || !nextBridgeSupported(in) || startBridgeWanted(in, StartOptions{}) {
		t.Fatal("Next Play must not use classic control", err)
	}
	opt := StartOptions{}
	settings := nextBridgeTestSettings(t, "", nil)
	boot, err := m.prepareNextBridge(in, &opt, settings)
	if err != nil || opt.nextBridgeWanted || opt.bridgeMarker || boot.NextBridge != "" {
		t.Fatal("legacy preference opted in")
	}
	if _, err := m.Bridge(ctx, i, "install"); errs.CodeOf(err) != errs.Unsupported {
		t.Fatal("missing bundle accepted", err)
	}
	if err := m.setNextBridge(ctx, i, "", nextBridgeID()); err != nil {
		t.Fatal(err)
	}
	if err := m.setNextBridge(ctx, i, "", ""); err == nil {
		t.Fatal("old writer overwrote a new setting")
	}
	in, err = m.instance(i)
	if err != nil || in.NextBridge != nextBridgeID() {
		t.Fatal("missing pinned state", err)
	}
	opt = StartOptions{}
	boot, err = m.prepareNextBridge(in, &opt, settings)
	if err != nil || opt.nextBridgeWanted || boot.NextBridge != "" || in.NextBridge == "" {
		t.Fatal("missing bundle must boot stock without changing original snapshot")
	}
	bridgeFindQemu = func(*Manager, int) (host.Process, bool, error) { return host.Process{}, true, nil }
	if _, err := m.RestoreBridge(ctx, i); errs.CodeOf(err) != errs.Busy {
		t.Fatal("recovery must never stop a running instance", err)
	}
	bridgeFindQemu = func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil }
	checked := false
	bridgeStart = func(m *Manager, ctx context.Context, i int, o StartOptions) (*StartResult, error) {
		trial, err := m.instance(i)
		if err != nil || trial.NextBridge != nextBridgeRecovery || !o.Window || o.Headless || !o.NoBridge ||
			!o.bridgeLocked || o.bridgeMarker || o.nextBridgeAction != "restore" {
			t.Fatalf("unsafe recovery %+v, %v", o, err)
		}
		return &StartResult{Launched: true, nextBridgeChecked: checked}, nil
	}
	if _, err := m.RestoreBridge(ctx, i); errs.CodeOf(err) != errs.NotReady {
		t.Fatal("unverified boot reported success", err)
	}
	pending, err := m.instance(i)
	if err != nil || pending.NextBridge != nextBridgeRecovery {
		t.Fatal("lost failed transaction", err)
	}
	info := m.instanceInfo(ctx, pending, nil, nil)
	if !info.BridgeRecovery || !info.EngineCaps.Bridge || info.BridgeRetry || info.Bridge != bridgeStatePending {
		t.Fatal("missing recovery action")
	}
	checked = true
	sr, err := m.RestoreBridge(ctx, i)
	if err != nil || !sr.NextBridgeRestored || m.Root.InstanceMeta(i).Has(avd.NextBridgeKey) ||
		fileOrDirExists(bridgeMarker(m.Root, i)) || m.bridgeRecoveryPending(i) {
		t.Fatal("recovery touched classic state or did not finish", err)
	}
	if _, err := m.prepareNextBridge(in, &opt, settings); err == nil {
		t.Fatal("a queued start used an obsolete opt-in")
	}
}

func TestB6HeadlessTrialNeedsProcessIdentity(t *testing.T) {
	m, i := b6Manager(t)
	ctx := context.Background()
	if err := m.setNextBridge(ctx, i, "", nextBridgeID()); err != nil {
		t.Fatal(err)
	}
	for _, q := range []host.Process{{}, {PID: 1}, {Created: 1}} {
		bridgeStart = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
			return &StartResult{Launched: true, nextBridgeChecked: true, qemu: q}, nil
		}
		result, err := m.Bridge(ctx, i, "uninstall")
		if !errors.Is(err, errBootStopped) || result == nil || result.Stopped {
			t.Fatal("unidentified boot treated as our own", err)
		}
		if q.PID != 0 && (!strings.Contains(err.Error(), fmt.Sprintf("PID %d", q.PID)) ||
			!strings.Contains(err.Error(), fmt.Sprintf("modavd stop %d", i))) {
			t.Fatal("missing PID and normal-shutdown instructions", err)
		}
		if state, _ := m.Root.InstanceMeta(i).Get(avd.NextBridgeKey).Str(); state != nextBridgeRecovery {
			t.Fatal("lost recovery on unidentified boot")
		}
	}
	bridgeStart = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return &StartResult{Launched: true, qemu: host.Process{PID: 1, Created: 1}}, context.DeadlineExceeded
	}
	result, err := m.Bridge(ctx, i, "uninstall")
	if err != context.DeadlineExceeded || !result.Stopped {
		t.Fatal("failed headless launch did not preserve startup error and shut down owned trial", err)
	}
}

func TestB6CloneStartsWithoutBridgeConsent(t *testing.T) {
	for _, state := range []string{nextBridgeID(), nextBridgeRecovery} {
		t.Run(state[:7], func(t *testing.T) {
			m, _, i, _, _ := nextCloneSetup(t)
			ctx := context.Background()
			if err := m.setNextBridge(ctx, i, "", state); err != nil {
				t.Fatal(err)
			}
			cloned, err := m.Clone(ctx, i, CloneRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if src, _ := m.Root.InstanceMeta(i).Get(avd.NextBridgeKey).Str(); src != state {
				t.Fatal("source state changed")
			}
			if cloned.Instance.Bridge != bridgeStateOff || cloned.Instance.EngineCaps.Bridge ||
				cloned.Instance.BridgeRecovery || m.Root.InstanceMeta(cloned.Instance.Index).Has(avd.NextBridgeKey) {
				t.Fatal("clone inherited a bridge request")
			}
		})
	}
}

func TestB6PendingSwitchOnlyRestartsAnOwnedColdBoot(t *testing.T) {
	pair := syntheticNextBridge(t)
	live := nextModuleState{pending: &nextModuleFiles{}}
	var rec linkerAliasRecord
	if !live.pendingBridgeSwitch(setupLaunched, rec, nil, pair, nextBridgeTestPayload(t, pair)) ||
		live.pendingBridgeSwitch(setupAdopted, rec, nil, pair, nextBridgeTestPayload(t, pair)) ||
		live.pendingBridgeSwitch(setupLaunched, rec, nil, nil, nextBridgeTestPayload(t, nil)) {
		t.Fatal("incorrect activation decision")
	}
	live.bridgeFiles = map[string]string{}
	if !live.pendingBridgeSwitch(setupLaunched, rec, nil, nil, nextBridgeTestPayload(t, nil)) || live.pendingBridgeSwitch(setupAdopted, rec, nil, nil, nextBridgeTestPayload(t, nil)) {
		t.Fatal("incorrect withdrawal decision")
	}
	live.pending = nil
	if live.pendingBridgeSwitch(setupLaunched, rec, nil, nil, nextBridgeTestPayload(t, nil)) {
		t.Fatal("non-pending state requested restart")
	}
}

func TestB6SettingsAndProof(t *testing.T) {
	settings := nextBridgeTestSettings(t, "", nil)
	if !settings.NDKTablePatch || nextBridgeSettings(settings) != nil || settings.NDKTablePatch {
		t.Fatal("auto did not preserve the stock translation library")
	}
	for _, cfg := range []string{"ndk_table_patch = true", "next_kernelsu = \"off\""} {
		if nextBridgeSettings(nextBridgeTestSettings(t, cfg, nil)) == nil {
			t.Fatalf("overrode %s", cfg)
		}
	}
	expected := nextBridgeLists{"org.example", "0", "0"}
	out := b5ID + "\norg.example\n0\n0\n\nok"
	if !nextBridgeVerified(adb.Result{Out: out}, b5ID, &expected) {
		t.Fatal("complete reply rejected")
	}
	for _, bad := range []adb.Result{
		{Out: out, Code: 1}, {Out: strings.Replace(out, b5ID, "", 1)}, {Out: out + "\nextra"},
		{Out: strings.Replace(out, "org.example", "org.other", 1)},
		{Out: strings.Replace(out, "\n\n", "\n"+expected.marker('a')+"\n", 1)},
	} {
		if nextBridgeVerified(bad, b5ID, &expected) {
			t.Fatal("stale, incomplete, or different trial accepted")
		}
	}
	in := &avd.Instance{Engine: engine.Next, Config: avd.NewIni()}
	for _, image := range []string{"google_apis", "google_apis_playstore/arm64-v8a"} {
		in.Config.Set("image.sysdir.1", "system-images/android-37.0/"+image+"/x86_64/")
		if nextBridgeSupported(in) {
			t.Fatal("unsupported image accepted")
		}
	}
}

// Optional local proof against the frozen production inputs. Only copy and
// hash the two files; no guest, emulator, network or native library loading.
func TestB6PinnedPair(t *testing.T) {
	dir := os.Getenv("MODAVD_TEST_NEXT_BRIDGE")
	if dir == "" {
		t.Skip("no frozen Next bridge fixtures supplied")
	}
	m, i := b6Manager(t)
	ctx := context.Background()
	for _, file := range nextBridgeProfile().Files {
		b, err := os.ReadFile(filepath.Join(dir, file.Name))
		if err != nil {
			t.Fatal(err)
		}
		putNextBridgeFixture(t, filepath.Join(m.Root.EngineEmulatorDir(), "bridge-next"), file.Name, b)
	}
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	o := StartOptions{}
	if _, err := m.prepareNextBridge(in, &o, nextBridgeTestSettings(t, "", nil)); err != nil || o.nextBridgeWanted {
		t.Fatal("a bundled pair enabled itself")
	}
	bridgeStart = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		in, err := m.instance(i)
		if err != nil || in.NextBridge != nextBridgeRecovery || opt.Window || !opt.Headless || !opt.bridgeLocked {
			t.Fatal("bad transaction", err)
		}
		settings := nextBridgeTestSettings(t, "", nil)
		snapshot, err := m.prepareNextBridge(in, &opt, settings)
		install := opt.nextBridgeAction == "install"
		if err != nil || opt.nextBridgeWanted != install || (snapshot.NextBridge == nextBridgeID()) != install || opt.bridgeMarker {
			t.Fatal("unexpected launch selection", err)
		}
		plan := launchPlan{engine: engine.Next, args: []string{"-ramdisk", "test.img"}}
		if err := plan.addNextBridgeBootArgs(snapshot, opt.nextBridgeWanted, settings); err != nil ||
			strings.Contains(strings.Join(plan.args, " "), nextBridgeBootPrefix) != install {
			t.Fatal("unexpected boot arguments", err)
		}
		return &StartResult{Launched: true, nextBridgeChecked: true, qemu: host.Process{PID: 1, Created: 1}}, nil
	}
	result, err := m.Bridge(ctx, i, "install")
	if err != nil || !result.Installed || !result.Stopped {
		t.Fatal("install", err)
	}
	in, err = m.instance(i)
	if err != nil || in.NextBridge != nextBridgeID() {
		t.Fatal("missing consent", err)
	}
	for _, op := range []StartOptions{{}, {NoBridge: true}, {watchQemu: &host.Process{}}} {
		copy, err := m.prepareNextBridge(in, &op, nextBridgeTestSettings(t, "", nil))
		if err != nil || op.bridgeMarker || op.nextBridgeWanted != (!op.NoBridge && op.watchQemu == nil) ||
			copy.NextBridge != nextBridgeID() {
			t.Fatal("wrong opt-out", err)
		}
	}
	result, err = m.Bridge(ctx, i, "uninstall")
	if err != nil || result.Installed || !result.Stopped || m.Root.InstanceMeta(i).Has(avd.NextBridgeKey) ||
		fileOrDirExists(bridgeMarker(m.Root, i)) {
		t.Fatal("uninstall", err)
	}
	putNextBridgeFixture(t, filepath.Join(m.Root.EngineEmulatorDir(), "bridge-next"), "libmodavd_gate.so", []byte("classic"))
	if _, err := m.Bridge(ctx, i, "install"); errs.CodeOf(err) != errs.NotReady || m.Root.InstanceMeta(i).Has(avd.NextBridgeKey) {
		t.Fatal("mixed package started a trial", err)
	}
}

// A completed owned cold boot publishes a recovery record on verified
// fallback. An adoption may report other list errors, but must not
// repeat the list warning or change metadata for a known stock fallback.
func TestB6InterruptedStartRecoveryRecord(t *testing.T) {
	for _, tc := range []struct {
		name, receipt, warning string
		mode                   bootSetup
		recovery               bool
	}{
		{name: "owned marked fallback", mode: setupLaunched, receipt: nextBridgeTrialMarked, warning: "本次未加载执行桥", recovery: true},
		{name: "owned unmarked fallback is a warning only", mode: setupLaunched, receipt: nextBridgeTrialUnmarked, warning: "未更改设置；下次冷启动会重试"},
		{name: "adopted marked fallback", mode: setupAdopted, receipt: nextBridgeTrialMarked},
		{name: "adopted unmarked fallback keeps existing warning", mode: setupAdopted, receipt: nextBridgeTrialUnmarked, warning: "名单未确认"},
		{name: "missing receipt on cold boot", mode: setupLaunched},
		{name: "unknown list failure", mode: setupAdopted, warning: "名单未确认"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			noQemuProcesses(t)
			created := nextBootInstance(t, m, CreateRequest{})
			i := created.Index
			ctx := t.Context()
			if err := m.setNextBridge(ctx, i, "", nextBridgeID()); err != nil {
				t.Fatal(err)
			}
			in, err := m.instance(i)
			if err != nil {
				t.Fatal(err)
			}
			col := &logx.Collector{}
			m = m.withLog(col.Sink())
			fallback, _ := nextBridgeFallbackScript(b5ID, false)
			m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
				switch args[len(args)-1] {
				case fallback:
					if tc.receipt != "" {
						fmt.Fprintln(out, tc.receipt)
						return 0
					}
				case "sys.boot_completed":
					fmt.Fprintln(out, "1")
					return 0
				case guestBootScript:
					fmt.Fprintln(out, "1\n"+b5ID)
					return 0
				case nextListsProbe():
					if tc.mode == setupLaunched {
						t.Fatal("cold boot must not send lists via the live path")
					}
				default:
					t.Fatalf("unexpected guest command: %q", args)
				}
				return 1
			}
			m.setupNextBridgeLists(ctx, in, nextBridgeTestSettings(t, "", nil), tc.mode, StartOptions{nextBridgeWanted: true}, b5ID)
			state, _ := m.Root.InstanceMeta(i).Get(avd.NextBridgeKey).Str()
			want := nextBridgeID()
			if tc.recovery {
				want = nextBridgeRecovery
			}
			msgs := col.Messages()
			warningOK := tc.warning == "" && len(msgs) == 0 ||
				tc.warning != "" && len(msgs) == 1 && strings.Contains(msgs[0], tc.warning)
			if state != want || !warningOK {
				t.Fatalf("state=%q, messages=%q", state, msgs)
			}
			if tc.recovery {
				q := fakeProcessAt(4216, time.Now())
				savedScan := qemuScan
				t.Cleanup(func() { qemuScan = savedScan })
				qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
				m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: b5ID})
				l, err := m.watchStartLock(i)
				if err != nil {
					t.Fatal(err)
				}
				// Pass the original pre-write instance, just as start does.
				started := StartResult{Instance: m.instanceInfoAfterStart(ctx, in, &q)}
				l.Unlock()
				list, err := m.List(ctx)
				if err != nil || len(list.Instances) != 1 {
					t.Fatalf("list after Start: %+v %v", list, err)
				}
				got := list.Instances[0]
				if started.Instance.Bridge != bridgeStatePending || !started.Instance.BridgeRecovery ||
					started.Instance.Busy != "" || got.Bridge != started.Instance.Bridge || got.BridgeRecovery != started.Instance.BridgeRecovery {
					t.Fatalf("start=(%q %t %q), list=(%q %t %q)", started.Instance.Bridge, started.Instance.BridgeRecovery,
						started.Instance.Busy, got.Bridge, got.BridgeRecovery, got.Busy)
				}
			}
		})
	}
}

// Keep real command admission, nested Start/coldRestart and Stop. Guest and
// launcher I/O are fakes, so a failed second launch can never leave a real QEMU.
func TestB6NestedNextTrialFailureCleanup(t *testing.T) {
	for _, tc := range []struct {
		name                                                    string
		pidDelta                                                uint32
		reused, missing, cleaned, firstMissing, launchedUnknown bool
	}{
		{name: "owned second boot", cleaned: true},
		{name: "same PID reused", reused: true},
		{name: "different PID", pidDelta: 1},
		{name: "unverifiable observed creation time after second boot", missing: true},
		{name: "unverifiable creation time on failed second launch", launchedUnknown: true},
		{name: "unverifiable creation time before restart", firstMissing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			noQemuProcesses(t)
			in := nextBootInstance(t, m, CreateRequest{})
			ctx, i := t.Context(), in.Index
			if err := m.setNextBridge(ctx, i, "", nextBridgeID()); err != nil {
				t.Fatal(err)
			}
			oldStep, oldScan, oldStop := startInstanceStep, qemuScan, stopOpsOf
			t.Cleanup(func() { startInstanceStep, qemuScan, stopOpsOf = oldStep, oldScan, oldStop })
			first := fakeProcessAt(4216, time.Now().Add(-time.Minute))
			second := fakeProcessAt(4226, time.Now())
			current := host.Process{}
			qemuScan = func([]int) map[int]host.Process {
				if current.PID != 0 {
					return map[int]host.Process{i: current}
				}
				return nil
			}
			var stops []host.Process
			stopOpsOf = func(_ *Manager, _ context.Context, index int, got host.Process) stopOps {
				if index != i || got != first && got != second {
					t.Fatalf("refused to stop unowned process: %d %+v", index, got)
				}
				stops = append(stops, got)
				return (&stopFake{syncOK: true, onGraceful: func() { current = host.Process{} }}).ops()
			}
			bootFailure := errors.New("inert second cold boot failure")
			bootCount := 0
			startInstanceStep = func(mm *Manager, _ context.Context, inst *avd.Instance, opt StartOptions, _ time.Time) (*StartResult, error) {
				bootCount++
				if inst.Index != i || opt.nextBridgeAction != "uninstall" || !opt.bridgeLocked || !mm.lockHeld(i, "bridge") {
					t.Fatal("lost proven ownership of uninstall")
				}
				switch bootCount {
				case 1:
					current = first
					if tc.firstMissing {
						current.Created = 0
					}
					return &StartResult{Launched: true, qemu: first, nextRestart: true}, nil
				case 2:
					if !opt.nextRestarted || current.PID != 0 {
						t.Fatal("second cold boot did not follow the first shutdown")
					}
					current = second
					current.PID += tc.pidDelta
					if tc.reused {
						current.Created++
					}
					if tc.missing {
						current.Created = 0
					}
					launched := second
					if tc.launchedUnknown {
						launched.Created = 0
					}
					return &StartResult{Launched: true, qemu: launched}, bootFailure
				default:
					t.Fatal("unbounded restart")
					return nil, nil
				}
			}
			result, err := m.Bridge(ctx, i, "uninstall")
			wantErr, wantBoots, wantStops := bootFailure, 2, []host.Process{first}
			if tc.firstMissing {
				wantErr, wantBoots, wantStops = errBootStopped, 1, nil
			} else if tc.cleaned {
				wantStops = append(wantStops, second)
			}
			if !errors.Is(err, wantErr) || bootCount != wantBoots || result == nil || result.Stopped != tc.cleaned {
				t.Fatalf("the command must propagate the original error and accurate cleanup: %v %+v", err, result)
			}
			if !slices.Equal(stops, wantStops) || (current.PID == 0) != tc.cleaned {
				t.Fatalf("unsafe or missing cleanup: stopped=%+v current=%+v", stops, current)
			}
			msg := err.Error()
			hasAdvice := strings.Contains(msg, fmt.Sprintf("PID %d", current.PID)) &&
				strings.Contains(msg, fmt.Sprintf("modavd stop %d", i))
			if want := tc.firstMissing || tc.missing || tc.launchedUnknown; hasAdvice != want {
				t.Fatalf("manual stop advice present = %t, want %t: %v", hasAdvice, want, err)
			}
			if state, _ := m.Root.InstanceMeta(i).Get(avd.NextBridgeKey).Str(); state != nextBridgeRecovery {
				t.Fatalf("failed trial lost recovery: %q", state)
			}
		})
	}
}

// Use the actual post-boot transaction step and real Start→coldRestart→Start
// orchestration, with only the owned guest/launcher I/O replaced by fixtures.
func TestB6InstallClearsTrialOnceAndReverifies(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	in := nextBootInstance(t, m, CreateRequest{})
	ctx, i := t.Context(), in.Index
	if err := m.setNextBridge(ctx, i, "", nextBridgeRecovery); err != nil {
		t.Fatal(err)
	}
	lock, err := m.lockBridgeOperation(i)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	oldStep, oldScan, oldStop := startInstanceStep, qemuScan, stopOpsOf
	t.Cleanup(func() { startInstanceStep, qemuScan, stopOpsOf = oldStep, oldScan, oldStop })
	first := fakeProcessAt(4216, time.Now().Add(-time.Minute))
	second := fakeProcessAt(4226, time.Now())
	current := host.Process{}
	qemuScan = func([]int) map[int]host.Process {
		if current.PID != 0 {
			return map[int]host.Process{i: current}
		}
		return nil
	}
	stops, boots, clears, verifies := 0, 0, 0, 0
	stopOpsOf = func(_ *Manager, _ context.Context, index int, got host.Process) stopOps {
		if index != i || got != first || current != first {
			t.Fatalf("unexpected stop target %d %+v", index, got)
		}
		stops++
		return (&stopFake{syncOK: true, onGraceful: func() { current = host.Process{} }}).ops()
	}
	firstID, secondID := b5ID, "11111111-2222-3333-4444-555555555555"
	cleanupScript, receipt := nextBridgeFallbackScript(firstID, true)
	m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
		switch args[len(args)-1] {
		case cleanupScript:
			if starts := boots; starts != 1 || current != first {
				t.Fatalf("wrong boot cleared marker: %d %+v", starts, current)
			}
			clears++
			fmt.Fprintln(out, receipt)
		case nextListsProbe():
			if boots != 2 || stops != 1 || clears != 1 || current != second {
				t.Fatal("verification must use the restarted guest")
			}
			verifies++
			fmt.Fprintf(out, "%s\ncom.hypergryph.arknights\n0\n0\n\nok\n", secondID)
		default:
			t.Fatalf("unexpected guest command %q", args)
		}
		return 0
	}
	startInstanceStep = func(mm *Manager, ctx context.Context, inst *avd.Instance, opt StartOptions, _ time.Time) (*StartResult, error) {
		boots++
		if boots > 2 || opt.nextBridgeAction != "install" || !opt.bridgeLocked || !mm.lockHeld(i, "bridge") ||
			opt.nextRestarted != (boots == 2) || current.PID != 0 {
			t.Fatal("invalid nested install boot")
		}
		current = first
		id := firstID
		if boots == 2 {
			current, id = second, secondID
		}
		result := &StartResult{Launched: true, qemu: current}
		mm.finishNextBridgeStart(ctx, inst, setupLaunched, id, opt, nextBridgeTestSettings(t, "", nil), result)
		return result, nil
	}
	result, err := m.Start(ctx, i, StartOptions{Headless: true, bridgeLocked: true, nextBridgeAction: "install"})
	if err != nil || result == nil || !result.nextBridgeChecked || result.nextRestart || result.qemu != second ||
		boots != 2 || stops != 1 || clears != 1 || verifies != 1 {
		t.Fatalf("install did not clear/restart/reverify once: %+v %v; boots=%d stops=%d clears=%d verifies=%d",
			result, err, boots, stops, clears, verifies)
	}
}
