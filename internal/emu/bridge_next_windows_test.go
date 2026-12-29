//go:build windows

// 合并自：bridge_backing_integration_test.go、bridge_next_control_windows_test.go、bridge_prep_test.go、bridge_recovery_windows_test.go、bridge_test.go、bridgeboot_windows_test.go、bridgegames_windows_test.go、compact_budget_integration_test.go、compact_budget_windows_test.go、compact_compressed_windows_test.go、compact_next_windows_test.go、compact_review_windows_test.go、compact_short_budget_test.go、directchain_windows_test.go、next_create_adb_windows_test.go、next_services_windows_test.go、nextdebloat_windows_test.go

package emu

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	emubridge "modavd/internal/emu/bridge"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/emu/guesttune"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/i18n"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"modavd/internal/win"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// ==================== bridge_backing_integration_test.go ====================
// MODAVD_TEST_SDK_ROOT supplies only qemu-img. Move a disposable root with real
// qcow2 clusters that differ from their bases, and compare the guest-visible disks.
func TestBridgeBackingRelocationIntegration(t *testing.T) {
	sdk := os.Getenv("MODAVD_TEST_SDK_ROOT")
	if sdk == "" {
		t.Skip("set MODAVD_TEST_SDK_ROOT to an SDK with qemu-img.exe")
	}
	qemu := filepath.Join(sdk, "emulator", "qemu-img.exe")
	t.Setenv("PATH", filepath.Dir(qemu)+string(os.PathListSeparator)+os.Getenv("PATH")) // DLLs of the packaged qemu-img
	parent := opsTestTempDir(t)
	path := filepath.Join(parent, "before")
	openRoot := func() (*Manager, *avd.Instance) {
		r, err := root.New(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg := avd.NewIni()
		cfg.Set("image.sysdir.1", avd.SystemImageSysdir)
		return New(r, nil), &avd.Instance{Dir: avd.Dir(r, 3), Index: 3, Config: cfg}
	}
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, root.MetadataFile), []byte(`{"sdkRoot":"alternate SDK"}`), 0600); err != nil {
		t.Fatal(err)
	}
	m, in := openRoot()
	imageDir := func() string { return filepath.Join(m.Root.RuntimeSDK(), root.SystemImageDir) }
	mkdir := func(dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	run := func(args ...string) {
		t.Helper()
		if b, err := exec.Command(qemu, args...).CombinedOutput(); err != nil {
			t.Fatalf("qemu-img %v: %v\n%s", args, err, b)
		}
	}
	mkdir(in.Dir)
	mkdir(imageDir())
	emuDir := filepath.Join(m.Root.RuntimeSDK(), "emulator")
	mkdir(emuDir)
	copyFile(t, qemu, filepath.Join(emuDir, "qemu-img.exe"))
	write(filepath.Join(in.Dir, bridgeMarkerName), nil)
	names := []string{"system.img", "vendor.img"}
	overlay := func(n string) string { return filepath.Join(in.Dir, n+".qcow2") }
	for i, n := range names {
		raw := bytes.Repeat([]byte{byte(42 + i)}, 1<<20)
		base := filepath.Join(imageDir(), n)
		write(base, raw)
		raw[0] = 5
		want := filepath.Join(parent, n+".expected")
		write(want, raw)
		run("convert", "-f", "raw", "-O", "qcow2", "-B", base, "-o", "backing_fmt=raw", want, overlay(n))
	}
	prepare := func() error { return m.prepareBridgeBackings(t.Context(), in) }
	// Enroll a legacy instance while its actual bases are still accessible.
	if err := prepare(); err != nil {
		t.Fatal(err)
	}
	originalSystem := read(overlay(names[0]))
	originalVendor := read(overlay(names[1]))
	proof := read(filepath.Join(in.Dir, bridgeBackingFile))
	dest := filepath.Join(parent, "after with spaces")
	if err := os.Rename(path, dest); err != nil {
		t.Fatal(err)
	}
	path = dest
	m, in = openRoot()
	reject := func(detail string) {
		t.Helper()
		err := prepare()
		if errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(err.Error(), detail) {
			t.Fatalf("want rejection with %q, got %v", detail, err)
		}
		if !bytes.Equal(originalSystem, read(overlay(names[0]))) || !bytes.Equal(originalVendor, read(overlay(names[1]))) {
			t.Fatal("rejected pair changed an overlay")
		}
	}
	record := filepath.Join(in.Dir, bridgeBackingFile)
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	reject("SHA-256")
	write(record, proof)
	// The old backing string is part of the evidence, even for an identical
	// candidate. An unrelated same-named SDK is insufficient.
	oldVendor := filepath.Join(parent, "before", "alternate SDK", root.SystemImageDir, names[1])
	orphan := filepath.Join(parent, "unrelated SDK", root.SystemImageDir, names[1])
	run("rebase", "-u", "-f", "qcow2", "-F", "raw", "-b", orphan, overlay(names[1]))
	if err := prepare(); errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(err.Error(), orphan) {
		t.Fatalf("unrelated source: %v", err)
	}
	run("rebase", "-u", "-f", "qcow2", "-F", "raw", "-b", oldVendor, overlay(names[1]))
	originalVendor = read(overlay(names[1]))
	vendor := filepath.Join(imageDir(), names[1])
	data := read(vendor)
	if err := os.Remove(vendor); err != nil {
		t.Fatal(err)
	}
	reject(vendor)
	data[8] ^= 1
	write(vendor, data)
	reject("SHA-256")
	data[8] ^= 1
	write(vendor, data)
	// Block only the second rename. The first header may already be installed;
	// both paths must still be provable after closing this handle and retrying.
	write(overlay(names[0])+".modavd-rebase.tmp", []byte("interrupted copy"))
	held, err := os.Open(overlay(names[1]))
	if err != nil {
		t.Fatal(err)
	}
	err = prepare()
	held.Close()
	if err == nil || bytes.Equal(originalSystem, read(overlay(names[0]))) || !bytes.Equal(originalVendor, read(overlay(names[1]))) {
		t.Fatalf("expected interruption after system, got %v", err)
	}
	if err := prepare(); err != nil {
		t.Fatalf("retry: %v", err)
	}
	for _, n := range names {
		info, err := m.qemuImgInfo(t.Context(), overlay(n))
		if err != nil || info.BackingFilename != filepath.Join(imageDir(), n) || info.BackingFilenameFmt != "raw" {
			t.Fatalf("repaired %s: %+v %v", n, info, err)
		}
		run("compare", "-f", "qcow2", "-F", "raw", overlay(n), filepath.Join(parent, n+".expected"))
	}
	final := read(overlay(names[0]))
	if err := prepare(); err != nil || !bytes.Equal(final, read(overlay(names[0]))) {
		t.Fatalf("repeat: %v", err)
	}
}

// ==================== bridge_next_control_windows_test.go ====================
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
	writeBridgeComponentFixture(t, m.Root, false)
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
	if _, err := m.Bridge(ctx, i, "install"); errs.CodeOf(err) != errs.NotReady {
		t.Fatal("declared but missing bundle accepted", err)
	}
	if err := m.setNextBridge(ctx, i, "", m.nextBridgeID()); err != nil {
		t.Fatal(err)
	}
	if err := m.setNextBridge(ctx, i, "", ""); err == nil {
		t.Fatal("old writer overwrote a new setting")
	}
	in, err = m.instance(i)
	if err != nil || in.NextBridge != m.nextBridgeID() {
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
	if err := m.setNextBridge(ctx, i, "", m.nextBridgeID()); err != nil {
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
		if q.PID != 0 && (!strings.Contains(errs.OutputOf(err), fmt.Sprintf("PID %d", q.PID)) ||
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
	for _, state := range []string{"pinned", nextBridgeRecovery} {
		t.Run(state, func(t *testing.T) {
			m, _, i, _, _ := nextCloneSetup(t)
			writeBridgeComponentFixture(t, m.Root, false)
			if state == "pinned" {
				state = m.nextBridgeID()
			}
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
	for _, cfg := range []string{"", "ndk_table_patch = true", "ndk_table_patch = false"} {
		if err := nextBridgeSettings(nextBridgeTestSettings(t, cfg, nil)); err != nil {
			t.Fatalf("%q: %v", cfg, err)
		}
	}
	if nextBridgeSettings(nextBridgeTestSettings(t, "next_kernelsu = \"off\"", nil)) == nil {
		t.Fatal("overrode KernelSU opt-out")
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

// A manifest-backed synthetic pair exercises the end-to-end admission and
// invalid-bundle checks without loading a DLL or starting an emulator.
func TestB6PinnedPair(t *testing.T) {
	m, i := b6Manager(t)
	ctx := context.Background()
	writeBridgeComponentFixture(t, m.Root, true)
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
		if err != nil || opt.nextBridgeWanted != install || (snapshot.NextBridge == m.nextBridgeID()) != install || opt.bridgeMarker {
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
	if err != nil || in.NextBridge != m.nextBridgeID() {
		t.Fatal("missing consent", err)
	}
	for _, op := range []StartOptions{{}, {NoBridge: true}, {watchQemu: &host.Process{}}} {
		copy, err := m.prepareNextBridge(in, &op, nextBridgeTestSettings(t, "", nil))
		if err != nil || op.bridgeMarker || op.nextBridgeWanted != (!op.NoBridge && op.watchQemu == nil) ||
			copy.NextBridge != m.nextBridgeID() {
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
			writeBridgeComponentFixture(t, m.Root, false)
			i := created.Index
			ctx := t.Context()
			if err := m.setNextBridge(ctx, i, "", m.nextBridgeID()); err != nil {
				t.Fatal(err)
			}
			in, err := m.instance(i)
			if err != nil {
				t.Fatal(err)
			}
			col := &logx.Collector{}
			m = m.withLog(col.Sink())
			fallback, _ := m.nextBridgeFallbackScript(b5ID, false)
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
				case m.nextListsProbe():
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
			want := m.nextBridgeID()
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
				started := StartResult{Instance: m.instanceInfoAfterStart(ctx, in, &q, nil)}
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
			writeBridgeComponentFixture(t, m.Root, false)
			ctx, i := t.Context(), in.Index
			if err := m.setNextBridge(ctx, i, "", m.nextBridgeID()); err != nil {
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
			hasAdvice := strings.Contains(errs.OutputOf(err), fmt.Sprintf("PID %d", current.PID)) &&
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
	writeBridgeComponentFixture(t, m.Root, false)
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
	cleanupScript, receipt := m.nextBridgeFallbackScript(firstID, true)
	m.ADB.Exec = func(_ context.Context, args []string, out, _ io.Writer) int {
		switch args[len(args)-1] {
		case cleanupScript:
			if starts := boots; starts != 1 || current != first {
				t.Fatalf("wrong boot cleared marker: %d %+v", starts, current)
			}
			clears++
			fmt.Fprintln(out, receipt)
		case m.nextListsProbe():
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

// ==================== bridge_prep_test.go ====================
// TestBridgePrepLaunch: a start asked for a window launches headless only when the bridge is surely installed after
// the launch (its marker not there yet, or the caller says so); with the marker there it launches as asked.
func TestBridgePrepLaunch(t *testing.T) {
	for _, c := range []struct {
		name                         string
		window, prep, bridge, marker bool
		want                         bool
	}{
		{"window, bridge wanted, no marker yet", true, false, true, false, true},
		{"window, marker there", true, false, true, true, false},
		{"window, marker there, caller knows", true, true, true, true, true},
		{"headless start", false, false, true, false, false},
		{"headless start, caller knows", false, true, true, true, false},
		{"no bridge", true, false, false, false, false},
		{"no bridge, caller knows", true, true, false, true, false},
	} {
		opt := StartOptions{Window: c.window, bridgePrep: c.prep}
		if got := bridgePrepLaunch(opt, c.bridge, c.marker); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestStartBridgePrepHeadless: the end of a start that launched an instance whose bridge is still to be installed.
// With a window asked for, every boot that only prepares (the cold boot after a script run that found the system not
// writable yet) is headless, and the last boot, a cold boot after a normal stop, has the window: either the one after
// the install (which loads the bridge), or one more when the instance is left headless. That windowed boot can retry
// installation once with the bridge lock still held. A headless start stays headless throughout.
// The starts here are fakes (bridgeStart): no emulator, a temporary root.
func TestStartBridgePrepHeadless(t *testing.T) {
	m, i := opsTestInstance(t)
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}
	start, guest, script := bridgeStart, bridgeGuest, bridgeScript
	t.Cleanup(func() { bridgeStart, bridgeGuest, bridgeScript = start, guest, script })
	ctx := context.Background()
	const stock = "libndk_translation.so"
	for _, c := range []struct {
		name         string
		window       bool  // the start asked for the window
		launchWindow bool  // how the start launched the first boot
		locked       bool  // the caller already holds the bridge lock
		codes        []int // the script's exit codes, in order (0 after them)
		loadedAfter  int   // the guest runs the bridge after this many cold boots (-1: never)
		wantRuns     int   // script invocations during this start
		want         []bool
	}{
		// the production case: marker placed by this start, so the first boot is headless; verity off, install, load
		{"window, prep launch, three rounds", true, false, false, []int{3, 0, 0}, 2, 3, []bool{false, true}},
		// the marker was there: the first boot had the window (not known before), the prep cold boot does not
		{"window, windowed launch, three rounds", true, true, false, []int{3, 0, 0}, 2, 3, []bool{false, true}},
		{"window, prep launch, installed in one round", true, false, false, []int{0, 0}, 1, 2, []bool{true}},
		// never writable: give the user the window and keep it open after the retry
		{"window, prep launch, never writable", true, false, false, []int{3, 3, 3}, -1, 3, []bool{false, true}},
		{"window, prep launch, retry fails", true, false, false, []int{1, 1}, -1, 2, []bool{true}},
		{"window, prep launch, retry succeeds", true, false, false, []int{3, 3, 0}, 3, 3, []bool{false, true, true}},
		{"window, caller holds the lock, retry succeeds", true, false, true, []int{3, 3, 0}, 3, 3, []bool{false, true, true}},
		{"window, prep launch, fallback already loaded", true, false, false, []int{3, 3}, 2, 2, []bool{false, true}},
		// the install's boot had the window, the bridge was still missing, the next round's boot only prepared
		{"window, loaded late", true, false, false, []int{0, 3, 0}, 3, 3, []bool{true, false, true}},
		// prep launch, and the guest has the bridge after all: one cold boot with the window
		{"window, prep launch, nothing to install", true, false, true, nil, 0, 0, []bool{true}},
		{"headless, three rounds", false, false, false, []int{3, 0, 0}, 2, 3, []bool{false, false}},
		{"headless, not writable twice", false, false, false, []int{3, 3}, -1, 2, []bool{false}},
	} {
		var starts []StartOptions
		bridgeStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
			starts = append(starts, opt)
			// what Start reports for a launch (the instance was stopped before each of these)
			return &StartResult{Launched: true, launchWindow: opt.Window && !opt.launchHeadless}, nil
		}
		bridgeGuest = func(*Manager, context.Context, int) string {
			if c.loadedAfter >= 0 && len(starts) >= c.loadedAfter {
				return bridgeProp
			}
			return stock
		}
		n := 0
		bridgeScript = func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
			if !m.lockHeld(i, "bridge") {
				t.Fatalf("%s: ran the install script without the bridge lock", c.name)
			}
			code := 0
			if n < len(c.codes) {
				code = c.codes[n]
			}
			n++
			return bridgeRun{Code: code, Last: "done"}, nil
		}
		opt := StartOptions{Window: c.window, bridgeLocked: c.locked, prefetchPackage: "com.example.game"}
		res, err := func() (*StartResult, error) {
			if c.locked {
				lock, err := m.lockBridgeOperation(i)
				if err != nil {
					return nil, err
				}
				defer lock.Unlock()
			}
			return m.afterStartBridge(ctx, i, opt, true, &StartResult{Launched: true, launchWindow: c.launchWindow})
		}()
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if n != c.wantRuns {
			t.Errorf("%s: ran the install script %d times, want %d", c.name, n, c.wantRuns)
		}
		got := make([]bool, len(starts))
		for k, o := range starts {
			got[k] = o.Window
			if o.prefetchPackage != opt.prefetchPackage || o.Launch != nil {
				t.Errorf("%s: cold boot %d: prefetch %q, launch %v", c.name, k+1, o.prefetchPackage, o.Launch)
			}
			if !o.NoBridge || o.Headless || o.bridgePrep || o.launchHeadless {
				t.Errorf("%s: cold boot %d: NoBridge %v Headless %v bridgePrep %v launchHeadless %v", c.name, k+1,
					o.NoBridge, o.Headless, o.bridgePrep, o.launchHeadless)
			}
		}
		if !equalBools(got, c.want) {
			t.Errorf("%s: cold boots with Window %v, want %v", c.name, got, c.want)
		}
		if res.launchWindow != c.window {
			t.Errorf("%s: the instance ends with window %v, want %v", c.name, res.launchWindow, c.window)
		}
		if c.loadedAfter >= 0 && len(starts) >= c.loadedAfter {
			for _, warning := range res.Warnings {
				if strings.Contains(warning, "没装上执行桥，下次开机再试") {
					t.Errorf("%s: a loaded bridge still warns of a retry: %s", c.name, warning)
				}
			}
		}
	}
}

// TestBridgeUninstallRestoresWindow: the uninstall's first cold boot on a windowed instance with the bridge is
// headless because a second one should follow; when the script then does not take the bridge off (no second cold
// boot), the instance still gets its window back with one more.
func TestBridgeUninstallRestoresWindow(t *testing.T) {
	m, i := opsTestInstance(t)
	windowed, _ := startSleeper(t) // a readable command line without -no-window
	findQemu, start, guest, script := bridgeFindQemu, bridgeStart, bridgeGuest, bridgeScript
	t.Cleanup(func() { bridgeFindQemu, bridgeStart, bridgeGuest, bridgeScript = findQemu, start, guest, script })
	var starts []StartOptions
	bridgeFindQemu = func(*Manager, int) (win.Process, bool, error) { return windowed, true, nil }
	bridgeStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		starts = append(starts, opt)
		return &StartResult{Launched: true, launchWindow: opt.Window}, nil
	}
	bridgeGuest = func(*Manager, context.Context, int) string { return bridgeProp }
	codes := []int{3, 1}
	n := 0
	bridgeScript = func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
		code := 0
		if n < len(codes) {
			code = codes[n]
		}
		n++
		return bridgeRun{Code: code, Last: "done"}, nil
	}
	if _, err := m.Bridge(context.Background(), i, "uninstall"); err != nil {
		t.Fatal(err)
	}
	got := make([]bool, len(starts))
	for k, o := range starts {
		got[k] = o.Window
	}
	if want := []bool{false, true}; !equalBools(got, want) {
		t.Fatalf("cold boots with Window %v, want %v", got, want)
	}
}

func equalBools(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if a[k] != b[k] {
			return false
		}
	}
	return true
}

// ==================== bridge_recovery_windows_test.go ====================
const oldBridgeID = `aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`

func bridgeUpdateFixture(t *testing.T, m *Manager, i int) *StartResult {
	t.Helper()
	dir := avd.Dir(m.Root, i)
	if err := os.MkdirAll(m.bridgePayloadDir(), 0700); err != nil {
		t.Fatal(err)
	}
	for _, f := range emubridge.PayloadFiles() {
		if err := os.WriteFile(filepath.Join(m.bridgePayloadDir(), f.Name), []byte(f.Name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range systemOverlayFiles {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("old "+n), 0600); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := emubridge.CaptureBackup(context.Background(), dir, m.bridgePayloadID(), hostDiskFree)
	if err != nil {
		t.Fatal(err)
	}
	return &StartResult{Launched: true, bridgeSnapshot: snap}
}

func bridgeUpdateHomeScreen(t *testing.T, m *Manager) {
	t.Helper()
	startFakePrivateServer(t, m)
	t.Setenv(fakeAdbEnv, "client")
	t.Setenv(fakeAdbLogEnv, filepath.Join(testutil.TempDir(t), "adb.log"))
	t.Setenv(fakeAdbForegroundEnv, "top: topResumedActivity=null\nhome: de.jrpie.android.launcher/de.jrpie.android.launcher.ui.HomeActivity")
}

func TestRestoreBridgeAfterUpdateBootFailure(t *testing.T) {
	ctx := context.Background()
	m, i := opsTestInstance(t)
	dir := avd.Dir(m.Root, i)
	if err := m.setPlayStoreWanted(i, true); err != nil {
		t.Fatal(err)
	}
	if err := m.setGLES32Wanted(i, true); err != nil {
		t.Fatal(err)
	}
	bridgeUpdateHomeScreen(t, m)
	res := bridgeUpdateFixture(t, m, i)
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write := func(name, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("userdata-qemu.img.qcow2", "user data")
	meta := read(m.Root.MetadataPath())
	config := read(filepath.Join(dir, "config.ini"))
	withVar(t, &bridgeGuestIDHook, func(*Manager, context.Context, int, bool) string { return oldBridgeID })
	withVar(t, &installerXOutdatedHook, func(*Manager, context.Context, int) bool { return false })
	installs := 0
	withVar(t, &bridgeScript, func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
		installs++
		if !m.bridgeRecoveryPending(i) {
			t.Fatal("guest touched before recording recovery state")
		}
		write("system.img.qcow2", "updated")
		return bridgeRun{Last: "updated", LogFile: "bridge.log"}, nil
	})
	withVar(t, &bridgeStart, func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		if !opt.NoBridge || !opt.bridgeRecovery {
			t.Fatalf("unguarded boot: %+v", opt)
		}
		return nil, errs.WithDetail(errs.New(errs.Timeout, "boot failed"), "boot_diag_dir", "diag")
	})
	_, err := m.updateBridge(ctx, i, StartOptions{}, res)
	if errs.CodeOf(err) != errs.Timeout || errs.DetailsOf(err)[errs.Reason] != emubridge.RecoveryReason || errs.DetailsOf(err)["boot_diag_dir"] != "diag" || !strings.Contains(errs.As(err).Advice, "bridge.log") {
		t.Fatal(err)
	}
	m = New(m.Root, nil) // the manager was reopened
	m.discardUnusedBridgeBackup(i)
	if !m.mustInfo(t, i).BridgeRecovery {
		t.Fatal("missing recovery action")
	}
	if _, err = m.Start(ctx, i, StartOptions{NoBridge: true}); errs.DetailsOf(err)[errs.Reason] != emubridge.RecoveryReason {
		t.Fatal(err)
	}
	if err = m.GLES32Check(i, "off"); errs.DetailsOf(err)[errs.Reason] != emubridge.RecoveryReason {
		t.Fatal(err)
	}
	if _, err = m.Bridge(ctx, i, "uninstall"); errs.DetailsOf(err)[errs.Reason] != emubridge.RecoveryReason {
		t.Fatal(err)
	}
	for _, kind := range []string{"start", "stop", "bridge", "guest", "create", bridgeTaskLock, bridgeBootLock, "disk"} {
		l, ok, e := host.TryLock(m.lockPath(i, kind))
		if e != nil || !ok {
			t.Fatalf("lock %s: %v", kind, e)
		}
		_, err = m.RestoreBridge(ctx, i)
		l.Unlock()
		if errs.CodeOf(err) != errs.Busy {
			t.Fatalf("lock %s: %v", kind, err)
		}
	}
	running := true
	withVar(t, &bridgeFindQemu, func(*Manager, int) (host.Process, bool, error) { return host.Process{}, running, nil })
	if _, err = m.RestoreBridge(ctx, i); errs.CodeOf(err) != errs.Busy {
		t.Fatal(err)
	}
	running = false
	const bootID = "e12bdc26-6dd3-4cb5-a597-0e40adce7814"
	if err := m.beginInstallerX(i, bootID); err != nil {
		t.Fatal(err)
	}
	if _, err = m.RestoreBridge(ctx, i); !installerXNeedsRecovery(err) || m.mustInfo(t, i).BridgeRecovery {
		t.Fatal(err)
	}
	if _, err = m.Bridge(ctx, i, keepStockInstallerAction); !installerXNeedsRecovery(err) {
		t.Fatal(err)
	}
	running = true
	withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) { return true, bootID, false })
	withVar(t, &installerXRecoveryHook, func(_ *Manager, _ context.Context, _ int, action, id string) error {
		if action != "recover" || id != bootID {
			t.Fatal(action, id)
		}
		return nil
	})
	repaired, err := m.Bridge(ctx, i, "recover-installer")
	if err != nil || !strings.Contains(repaired.Message, "恢复更新前的执行桥") || m.installerXPending(i) || !m.bridgeRecoveryPending(i) {
		t.Fatalf("installer + bridge: %+v %v", repaired, err)
	}
	running = false
	// Even a missed process must not let restoration touch a live disk.
	dataWriter, err := os.OpenFile(filepath.Join(dir, "userdata-qemu.img.qcow2"), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.RestoreBridge(ctx, i)
	dataWriter.Close()
	if errs.CodeOf(err) != errs.Busy || !markerExists(bridgeMarker(m.Root, i)) || string(read(filepath.Join(dir, "system.img.qcow2"))) != "updated" {
		t.Fatalf("live disk accepted: %v", err)
	}
	write(filepath.Join(emubridge.BackupDir, "vendor.img.qcow2"), "damaged")
	if _, err = m.RestoreBridge(ctx, i); errs.CodeOf(err) != errs.NotReady || string(read(filepath.Join(dir, "system.img.qcow2"))) != "updated" {
		t.Fatal(err)
	}
	write(filepath.Join(emubridge.BackupDir, "vendor.img.qcow2"), "old vendor.img.qcow2")
	// A sharing violation after the marker was parked leaves a safe retry.
	locked, err := host.OpenStableRead(filepath.Join(dir, "vendor.img.qcow2"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.RestoreBridge(ctx, i)
	locked.Close()
	if err == nil || markerExists(bridgeMarker(m.Root, i)) || !m.bridgeRecoveryPending(i) {
		t.Fatalf("incomplete restore exposed: %v", err)
	}
	// A failed verification boot must leave the same original backup usable.
	if _, err = m.RestoreBridge(ctx, i); errs.CodeOf(err) != errs.Timeout || !m.bridgeRecoveryPending(i) {
		t.Fatal(err)
	}
	write("vendor.img.qcow2", "interrupted")
	withVar(t, &bridgeGuest, func(*Manager, context.Context, int) string { return bridgeProp })
	bridgeStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		if !opt.Window || !opt.bridgeRecovery || !opt.NoBridge || !m.bridgeRecoveryPending(i) {
			t.Fatal(opt)
		}
		for _, n := range systemOverlayFiles {
			if string(read(filepath.Join(dir, n))) != "old "+n {
				t.Fatal(n)
			}
		}
		return &StartResult{Launched: true}, nil
	}
	// Keep one backup open for reading. The restore can copy it, but Windows
	// refuses the cleanup until the handle closes. Do not race a just-deleted
	// directory by recreating it to simulate a leftover backup.
	leftover := filepath.Join(dir, emubridge.BackupDir, "system.img.qcow2")
	pin, err := host.OpenStableRead(leftover)
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.RestoreBridge(ctx, i)
	pin.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !markerExists(leftover) {
		t.Fatal("expected a locked backup after restore")
	}
	if m.bridgeRecoveryPending(i) || m.mustInfo(t, i).BridgeRecovery || !bytes.Equal(meta, read(m.Root.MetadataPath())) || !bytes.Equal(config, read(filepath.Join(dir, "config.ini"))) || string(read(filepath.Join(dir, "userdata-qemu.img.qcow2"))) != "user data" {
		t.Fatal("unexpected state after restore")
	}
	if _, err = m.RestoreBridge(ctx, i); errs.CodeOf(err) != errs.NotReady {
		t.Fatal(err)
	}
	// Even a cache hit must clean up the backup that was previously locked.
	r, err := m.updateBridge(ctx, i, StartOptions{}, &StartResult{Launched: true})
	if err != nil || installs != 1 || len(r.Warnings) != 0 {
		t.Fatalf("failed payload retried: %d %+v %v", installs, r, err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, emubridge.BackupDir)); !os.IsNotExist(err) {
		t.Fatalf("leftover backup after unlock: %v %v", entries, err)
	}
	if err = os.WriteFile(filepath.Join(m.bridgePayloadDir(), emubridge.PayloadFiles()[0].Name), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	b := m.newBridgeBoot(i, bridgeBootState{}, nil)
	defer b.finish(nil, nil)
	if b.prepareBackup(ctx) == nil {
		t.Fatal("new payload not eligible")
	}
}

func TestBridgeUpdateBackupCleanup(t *testing.T) {
	m, i := opsTestInstance(t)
	bridgeUpdateFixture(t, m, i)
	backup := filepath.Join(avd.Dir(m.Root, i), emubridge.BackupDir)
	file := filepath.Join(backup, "system.img.qcow2")
	pin, err := host.OpenStableRead(file)
	if err != nil {
		t.Fatal(err)
	}
	// The vendor file comes after the locked system file in the cleanup pass.
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer pin.Close()
		deadline := time.Now().Add(time.Second)
		for markerExists(filepath.Join(backup, "vendor.img.qcow2")) && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	}()
	emubridge.DiscardBackup(filepath.Dir(backup))
	<-done
	if entries, err := os.ReadDir(backup); !os.IsNotExist(err) {
		t.Fatalf("cleanup after brief sharing violation: %v %v", entries, err)
	}
}

func TestBridgeUpdateBackupSpace(t *testing.T) {
	m, i := opsTestInstance(t)
	bridgeUpdateFixture(t, m, i)
	b := m.newBridgeBoot(i, bridgeBootState{}, nil)
	defer b.finish(nil, nil)
	withVar(t, &hostDiskFree, func(string) (uint64, error) { return (minFreeDiskGBToBoot << 30) + 200<<20, nil })
	if b.prepareBackup(context.Background()) != nil || markerExists(filepath.Join(avd.Dir(m.Root, i), emubridge.BackupDir)) || m.bridgeRecoveryPending(i) {
		t.Fatal("backup consumed boot headroom")
	}
}

func TestRestoreBridgeOldInstanceWithoutVendor(t *testing.T) {
	m, i := opsTestInstance(t)
	dir := avd.Dir(m.Root, i)
	res := bridgeUpdateFixture(t, m, i)
	if err := os.Remove(filepath.Join(dir, "vendor.img.qcow2")); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "config.ini")
	initial := "abi.type=x86_64\r\nhw.ramSize=4096\r\n"
	if err := os.WriteFile(config, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	snap, err := emubridge.CaptureBackup(context.Background(), dir, res.bridgeSnapshot.Payload, hostDiskFree)
	if err != nil {
		t.Fatal(err)
	}
	snap.Previous = oldBridgeID
	data, _ := json.Marshal(snap)
	if err := emudisk.WriteRecoveryRecord(filepath.Join(dir, emubridge.PendingFile), string(data)); err != nil {
		t.Fatal(err)
	}
	withVar(t, &bridgeFindQemu, func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil })
	vendor := filepath.Join(dir, "vendor.img.qcow2")
	if err := os.WriteFile(vendor, []byte("new vendor"), 0600); err != nil {
		t.Fatal(err)
	}
	extra := "# user setting\r\nhw.cpu.ncore=4\r\n"
	if err := os.WriteFile(config, []byte(initial+"hw.gltransport=asg\r\n"+extra), 0600); err != nil {
		t.Fatal(err)
	}
	withVar(t, &bridgeStart, func(*Manager, context.Context, int, StartOptions) (*StartResult, error) { return &StartResult{}, nil })
	if _, err := m.RestoreBridge(context.Background(), i); errs.CodeOf(err) != errs.NotReady || !m.bridgeRecoveryPending(i) {
		t.Fatalf("adopted boot accepted: %v", err)
	}
	if markerExists(vendor) {
		t.Fatal("unexpected vendor overlay")
	}
	if got, err := os.ReadFile(config); err != nil || string(got) != initial+extra {
		t.Fatalf("restore config: %q %v", got, err)
	}
	if err := os.WriteFile(vendor, []byte("new vendor after retry"), 0600); err != nil {
		t.Fatal(err)
	}
	changed := initial + extra + "hw.gltransport=pipe\r\n"
	if err := os.WriteFile(config, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	withVar(t, &bridgeGuestIDHook, func(*Manager, context.Context, int, bool) string { return oldBridgeID })
	bridgeStart = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return &StartResult{Launched: true}, nil
	}
	if _, err := m.RestoreBridge(context.Background(), i); err != nil || markerExists(vendor) || m.bridgeRecoveryPending(i) {
		t.Fatalf("retry after creating vendor: %v", err)
	}
	if got, err := os.ReadFile(config); err != nil || string(got) != changed {
		t.Fatalf("clobbered transport: %q %v", got, err)
	}
}

func TestBridgeUpdateAdviceTranslation(t *testing.T) {
	for _, advice := range []string{"", "用完整的新包覆盖解压一次", "模拟器要用 ModAVD 的发布包：从 https://github.com/ModAVD/ModAVD/releases 下载 ModAVD-<版本>-win-x64.zip，整个解压到这个目录"} {
		for _, log := range []string{"", "bridge.log"} {
			e := emubridge.RecoveryError(3, errs.New(errs.LaunchFailed, "failed").WithAdvice(advice), log)
			en := i18n.Translate(i18n.English, e.Advice)
			if i18n.HasHan(en) || !strings.Contains(en, "click Execution bridge to restore the previous one") || !strings.Contains(en, "modavd bridge 3 restore") || !strings.Contains(en, log) {
				t.Fatalf("untranslated: %q", en)
			}
			e = emubridge.RetryError(3, errs.New(errs.LaunchFailed, "failed").WithAdvice(advice), log)
			en = i18n.Translate(i18n.English, e.Advice)
			if i18n.HasHan(en) || !strings.Contains(en, "modavd start 3") || !strings.Contains(en, "modavd bridge 3 restore") || !strings.Contains(en, log) {
				t.Fatal(en)
			}
		}
	}
}

func TestBridgeUpdateRecoveryKeepsBootError(t *testing.T) {
	for _, reason := range []string{"port_in_use", errs.HypervisorAccessDenied, "stopped"} {
		cause := errs.WithDetail(errs.New(errs.LaunchFailed, "boot").WithAdvice("check the port"), errs.Reason, reason)
		err := emubridge.RecoveryError(3, cause, "")
		if errs.DetailsOf(err)[errs.Reason] != reason || errs.DetailsOf(err)[errs.BridgeRecovery] != "true" ||
			!strings.Contains(err.Advice, cause.Advice) || !strings.Contains(err.Advice, "「执行桥」") {
			t.Fatal(err)
		}
	}
}

func TestBridgeUpdateKeepsUncertainChanges(t *testing.T) {
	for _, tc := range []struct {
		name        string
		exit        int
		last, after string
		pending     bool
	}{
		{"script failed before changes", 1, "error", oldBridgeID, false},
		{"nonzero after partial replacement", 1, "error", strings.Repeat("b", 64), true},
		{"sync failed after all replacements", 1, "error", "current", true},
		{"adb lost after script", 1, "error", "", true},
		{"no-op", 0, "什么都没改", "current", false},
		{"cold boot still stale", 0, "updated", oldBridgeID, true},
		{"cold boot unreadable", 0, "updated", "", true},
		{"cold boot confirmed", 0, "updated", "current", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, i := opsTestInstance(t)
			res := bridgeUpdateFixture(t, m, i)
			bridgeUpdateHomeScreen(t, m)
			guest := oldBridgeID
			withVar(t, &bridgeGuestIDHook, func(*Manager, context.Context, int, bool) string { return guest })
			withVar(t, &installerXOutdatedHook, func(*Manager, context.Context, int) bool { return false })
			withVar(t, &bridgeScript, func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
				guest = tc.after
				if guest == "current" {
					guest = m.bridgePayloadID()
				}
				return bridgeRun{Code: tc.exit, Last: tc.last}, nil
			})
			boots := 0
			withVar(t, &bridgeStart, func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
				boots++
				return &StartResult{Launched: true}, nil
			})
			_, err := m.updateBridge(context.Background(), i, StartOptions{}, res)
			if (err != nil) != tc.pending || m.bridgeRecoveryPending(i) != tc.pending ||
				markerExists(filepath.Join(avd.Dir(m.Root, i), emubridge.BackupDir)) != tc.pending ||
				(boots == 1) != (tc.last == "updated") {
				t.Fatalf("pending=%t, cold boots=%d, err=%v", m.bridgeRecoveryPending(i), boots, err)
			}
			if !tc.pending {
				return
			}
			ctx := context.Background()
			b, release := holdBridgeTask(t, m, i, bridgeBootState{})
			defer release()
			snap, err := b.resumeUpdate(ctx)
			if tc.exit == 0 {
				if err == nil || snap != nil {
					t.Fatal("automatic retry after a failed cold boot")
				}
				return
			}
			if err != nil || snap == nil || snap.Retry || snap.Previous != oldBridgeID {
				t.Fatalf("script interruption: %+v %v", snap, err)
			}
			if saved := emubridge.Read(avd.Dir(m.Root, i)); saved == nil || saved.Retry {
				t.Fatal("retry was not consumed")
			}
			if err := m.finishBridgeUpdate(i, snap.Previous); err != nil {
				t.Fatal(err)
			}
			guest = oldBridgeID
			bridgeScript = func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
				saved := emubridge.Read(avd.Dir(m.Root, i))
				if saved == nil || saved.Retry || saved.Previous != oldBridgeID {
					t.Fatal("retry lost backup or rearmed")
				}
				guest = m.bridgePayloadID()
				return bridgeRun{Last: "updated"}, nil
			}
			// A normal launch hands this restored snapshot back to updateBridge.
			_, err = m.updateBridgeLocked(ctx, i, StartOptions{}, &StartResult{Launched: true, bridgeSnapshot: snap})
			if err != nil || boots != 1 || m.bridgeRecoveryPending(i) {
				t.Fatalf("retry: boots=%d err=%v", boots, err)
			}
		})
	}
}

func TestBridgeUpdateRetryAfterHostFailure(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		code, reason string
		retry        bool
	}{
		{errs.Busy, "port_in_use", true},
		{errs.Busy, "port_other_root", true},
		{errs.LaunchFailed, errs.HypervisorAccessDenied, true},
		{errs.Timeout, errs.HypervisorAccessDenied, true},
		{errs.Canceled, "stopped", true},
		{errs.Canceled, "canceled", true},
		{errs.Canceled, "", true},
		{errs.InsufficientMemory, "", true},
		{errs.LaunchFailed, "", false},
		{errs.NotReady, "", false},
		{errs.Timeout, "", false},
	} {
		t.Run(tc.code+"_"+tc.reason, func(t *testing.T) {
			m, i := opsTestInstance(t)
			dir := avd.Dir(m.Root, i)
			res := bridgeUpdateFixture(t, m, i)
			res.qemu.Created = 20
			bridgeUpdateHomeScreen(t, m)
			guest := oldBridgeID
			withVar(t, &bridgeGuestIDHook, func(*Manager, context.Context, int, bool) string { return guest })
			withVar(t, &installerXOutdatedHook, func(*Manager, context.Context, int) bool { return false })
			installs, boots := 0, 0
			withVar(t, &bridgeScript, func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
				installs++
				guest = m.bridgePayloadID()
				return bridgeRun{Last: "updated", LogFile: "test.log"}, os.WriteFile(filepath.Join(dir, "system.img.qcow2"), []byte("new"), 0600)
			})
			withVar(t, &bridgeStart, func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
				boots++
				if boots == 1 {
					return nil, errs.WithDetail(errs.New(tc.code, "failure").WithAdvice("original"), errs.Reason, tc.reason)
				}
				saved := emubridge.Read(dir)
				if saved == nil || saved.Retry || saved.RetryBoot || saved.PreviousQemu != 20 || !m.lockHeld(i, "bridge") || !m.lockHeld(i, bridgeTaskLock) || !opt.NoBridge || !opt.bridgeRecovery || !opt.Window {
					t.Fatalf("unguarded retry: %+v %+v", saved, opt)
				}
				return &StartResult{Launched: true}, nil
			})
			_, err := m.updateBridge(ctx, i, StartOptions{}, res)
			if errs.CodeOf(err) != tc.code || tc.reason != "" && errs.DetailsOf(err)[errs.Reason] != tc.reason || !strings.Contains(errs.As(err).Advice, "original") || !strings.Contains(errs.As(err).Advice, "test.log") || !strings.Contains(errs.As(err).Advice, " restore") || strings.Contains(errs.As(err).Advice, "modavd start") != tc.retry {
				t.Fatal(err)
			}
			m = New(m.Root, nil)
			info := m.mustInfo(t, i)
			if !info.BridgeRecovery || info.BridgeRetry != tc.retry {
				t.Fatalf("%+v", info)
			}
			if _, err = m.Start(ctx, i, StartOptions{NoBridge: true}); err == nil {
				t.Fatal("no-bridge bypassed recovery")
			}
			_, err = m.Start(ctx, i, StartOptions{Window: true})
			if !tc.retry {
				if err == nil || boots != 1 || !m.bridgeRecoveryPending(i) || !markerExists(filepath.Join(dir, emubridge.BackupDir)) {
					t.Fatal(err, boots)
				}
				return
			}
			got, _ := os.ReadFile(filepath.Join(dir, "system.img.qcow2"))
			checked, _ := os.ReadFile(filepath.Join(dir, emubridge.CheckedFile))
			if err != nil || string(got) != "new" || string(checked) != guest || installs != 1 || boots != 2 || m.bridgeRecoveryPending(i) || markerExists(filepath.Join(dir, emubridge.BackupDir)) {
				t.Fatalf("boots=%d installs=%d overlay=%q checked=%q err=%v", boots, installs, got, checked, err)
			}
		})
	}
}

func TestBridgeUpdateRetryVerification(t *testing.T) {
	ctx := context.Background()
	m, i := opsTestInstance(t)
	dir := avd.Dir(m.Root, i)
	s := bridgeUpdateFixture(t, m, i).bridgeSnapshot
	s.Previous, s.PreviousQemu, s.RetryBoot = oldBridgeID, 10, true
	stopped, cancel := context.WithCancelCause(ctx)
	cancel(errBootStopped)
	e := s.BootFailure(stopped, dir, i, ctxErr(stopped), "")
	if errs.DetailsOf(e)[errs.Reason] != "stopped" || !strings.Contains(errs.As(e).Advice, "modavd start") {
		t.Fatal(e)
	}
	if emubridge.RetryableBootFailure(errs.Wrap(errs.Canceled, context.DeadlineExceeded, "timeout")) {
		t.Fatal("deadline is not a user cancellation")
	}
	guest := s.Payload
	q := host.Process{PID: 1, Created: 10}
	stopOnRead := false
	withVar(t, &bridgeGuestIDHook, func(*Manager, context.Context, int, bool) string {
		if stopOnRead {
			if !m.recordStoppedQemu(i, q) {
				t.Fatal("failed to record stop")
			}
			if q.Created == 11 {
				return ""
			}
		}
		return guest
	})
	boots := 0
	up := false
	withVar(t, &bridgeFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) { return up, "", false })
	var failure error
	withVar(t, &bridgeStart, func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		boots++
		if boots == 7 && (opt.bridgeBoot.confirmQemu == nil || opt.bridgeBoot.confirmQemu.Created != q.Created) {
			t.Fatal("late verification was not bound to the running process")
		}
		return &StartResult{qemu: q}, failure
	})
	start := func(ok bool, want int) {
		t.Helper()
		_, err := m.Start(ctx, i, StartOptions{})
		if (err == nil) != ok || boots != want || m.bridgeRecoveryPending(i) == ok || markerExists(filepath.Join(dir, emubridge.BackupDir)) == ok {
			t.Fatalf("boot %d want %d err=%v", boots, want, err)
		}
	}
	save := func() {
		t.Helper()
		if err := s.Save(dir); err != nil {
			t.Fatal(err)
		}
	}
	save()
	start(false, 1) // cancellation left the original qemu with updated files
	q.Created = 11
	failure = errBootStopped
	start(false, 2) // another explicit stop, never loop within one start
	failure = errs.New(errs.Timeout, "timeout")
	start(false, 3)
	failure = nil
	start(false, 3) // no launch on an unconfirmed timeout
	up = true
	guest = oldBridgeID
	start(false, 3)
	save()
	start(false, 4) // even a successful boot of the old payload cannot commit
	guest = ""
	start(false, 4)
	save()
	start(false, 5)
	guest = s.Payload
	save()
	stopOnRead = true
	start(false, 6)
	if got := emubridge.Read(dir); got == nil || !got.RetryBoot {
		t.Fatal("stop during hash verification lost retry")
	}
	stopOnRead = false
	q.Created++
	s.RetryBoot = false
	save()
	stopOnRead = true
	start(false, 6) // an independent stop during the late probe must not cause a new launch
	stopOnRead = false
	q.Created++
	start(true, 7) // now the running guest demonstrably loaded the target
}

func TestBridgeUpdateLateGuestGone(t *testing.T) {
	m, i := opsTestInstance(t)
	dir := avd.Dir(m.Root, i)
	s := bridgeUpdateFixture(t, m, i).bridgeSnapshot
	s.Previous, s.PreviousQemu = oldBridgeID, 10
	if err := s.Save(dir); err != nil {
		t.Fatal(err)
	}
	withVar(t, &bridgeFindQemu, func(*Manager, int) (host.Process, bool, error) { return host.Process{PID: 1, Created: 11}, true, nil })
	withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) { return true, "", false })
	withVar(t, &bridgeGuestIDHook, func(*Manager, context.Context, int, bool) string { return s.Payload })
	withVar(t, &startFindQemu, func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil })
	_, err := m.Start(context.Background(), i, StartOptions{})
	saved := emubridge.Read(dir)
	if errs.CodeOf(err) != errs.LaunchFailed || saved == nil || saved.RetryBoot || !markerExists(filepath.Join(dir, emubridge.BackupDir)) {
		t.Fatal(err, saved)
	}
}

func TestBridgeUpdateMissingBackup(t *testing.T) {
	m, i := opsTestInstance(t)
	ctx := context.Background()
	dir := avd.Dir(m.Root, i)
	s := bridgeUpdateFixture(t, m, i).bridgeSnapshot
	s.Previous = oldBridgeID
	if err := s.Save(dir); err != nil {
		t.Fatal(err)
	}
	emubridge.DiscardBackup(dir)
	if _, err := m.Bridge(ctx, i, "restore"); errs.CodeOf(err) != errs.NotReady || !strings.Contains(errs.As(err).Advice, "keep-current") {
		t.Fatal(err)
	}
	guest := ""
	withVar(t, &bridgeGuestIDHook, func(_ *Manager, _ context.Context, _ int, requireAll bool) string {
		if !requireAll {
			t.Fatal("keep-current accepted a partial probe")
		}
		return guest
	})
	running := true
	withVar(t, &bridgeFindQemu, func(*Manager, int) (host.Process, bool, error) { return host.Process{}, running, nil })
	boots := 0
	withVar(t, &bridgeStart, func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
		boots++
		if !opt.NoBridge || !opt.Window || !opt.bridgeRecovery || !m.lockHeld(i, "bridge") || !m.lockHeld(i, bridgeTaskLock) || !m.lockHeld(i, bridgeBootLock) {
			t.Fatal(opt)
		}
		return &StartResult{Launched: true}, nil
	})
	if _, err := m.Bridge(ctx, i, "keep-current"); errs.CodeOf(err) != errs.Busy || boots != 0 {
		t.Fatal(err)
	}
	running = false
	for _, id := range []string{"", strings.Repeat("b", 64)} {
		guest = id
		if _, err := m.Bridge(ctx, i, "keep-current"); err == nil || !m.bridgeRecoveryPending(i) {
			t.Fatal(err)
		}
	}
	guest = s.Payload
	if r, err := m.Bridge(ctx, i, "keep-current"); err != nil || !r.Installed || m.bridgeRecoveryPending(i) || boots != 3 {
		t.Fatal(r, err)
	}
}

// Simulate the owner of QEMU's actual named close event exiting while the
// hash probe is still unwinding. The calling context itself stays live.
func TestBridgeUpdateWindowCloseDuringProbe(t *testing.T) {
	ctx := context.Background()
	me, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok || me.Created == 0 {
		t.Fatal("missing test process")
	}
	for _, tc := range []struct {
		name         string
		retry, close bool
	}{
		{"first", false, true},
		{"retry", true, true},
		{"unrelated event", false, false},
		{"unknown on retry", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, i := opsTestInstance(t)
			dir := avd.Dir(m.Root, i)
			res := bridgeUpdateFixture(t, m, i)
			res.qemu.Created = me.Created - 1
			bridgeUpdateHomeScreen(t, m)
			installs, boots, reads := 0, 0, 0
			withVar(t, &installerXOutdatedHook, func(*Manager, context.Context, int) bool { return false })
			withVar(t, &bridgeScript, func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
				installs++
				return bridgeRun{Last: "updated"}, nil
			})
			withVar(t, &bridgeStart, func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
				boots++
				if tc.retry && boots == 1 {
					return nil, errs.WithDetail(errs.New(errs.Busy, "port"), errs.Reason, "port_in_use")
				}
				q := me
				if reads != 0 {
					q.Created += 2 // another cold boot
				} else if !tc.close {
					q.Created++ // process exit without a matching window-close event
				}
				return &StartResult{Launched: true, qemu: q}, nil
			})
			withVar(t, &bridgeGuestIDHook, func(_ *Manager, probe context.Context, _ int, complete bool) string {
				if !complete {
					return oldBridgeID
				}
				reads++
				if reads > 1 {
					return m.bridgePayloadID()
				}
				t.Run("close event", func(t *testing.T) {
					if err := testBootCloseEvent(t, me)(); err != nil {
						t.Fatal(err)
					}
					if tc.retry && tc.close {
						select {
						case <-probe.Done():
						case <-time.After(2 * time.Second):
							t.Error("close did not interrupt verification")
						}
					}
				}) // release the event owner's handle before returning
				return ""
			})
			_, err := m.updateBridge(ctx, i, StartOptions{Window: true}, res)
			if tc.retry {
				if errs.DetailsOf(err)[errs.Reason] != "port_in_use" {
					t.Fatal(err)
				}
				_, err = m.Start(ctx, i, StartOptions{Window: true})
			}
			saved := emubridge.Read(dir)
			if saved == nil || saved.Retry || saved.RetryBoot != tc.close || reads != 1 || !markerExists(filepath.Join(dir, emubridge.BackupDir)) || ctx.Err() != nil {
				t.Fatalf("pending after probe: %+v reads=%d error=%v", saved, reads, err)
			}
			if tc.close && (errs.CodeOf(err) != errs.Canceled || !strings.Contains(errs.As(err).Advice, "modavd start")) {
				t.Fatal(err)
			}
			before := boots
			m = New(m.Root, nil)
			_, err = m.Start(ctx, i, StartOptions{Window: true})
			if !tc.close {
				if errs.CodeOf(err) != errs.NotReady || boots != before || !m.bridgeRecoveryPending(i) {
					t.Fatal("unknown failure was retried", err)
				}
				return
			}
			checked, _ := os.ReadFile(filepath.Join(dir, emubridge.CheckedFile))
			if err != nil || installs != 1 || boots != before+1 || reads != 2 || string(checked) != saved.Payload || m.bridgeRecoveryPending(i) {
				t.Fatalf("normal retry: installs=%d boots=%d reads=%d checked=%q error=%v", installs, boots, reads, checked, err)
			}
		})
	}
}

// A regular start is complete at ready. A bridge boot must still read the
// instance's state and hand the same process back for verification.
func TestBridgeUpdateCloseAfterReady(t *testing.T) {
	for _, at := range []string{"ready", "handoff"} {
		t.Run(at, func(t *testing.T) {
			s := newStartRun(t)
			s.owedMarker()
			task := s.m.newBridgeBoot(s.i, bridgeBootState{Round: newRound()}, nil)
			defer task.finish(nil, nil)
			closeWindow := func() {
				t.Run("owner exits", func(t *testing.T) {
					if err := testBootCloseEvent(t, s.q)(); err != nil {
						t.Fatal(err)
					}
				})
			}
			if at == "ready" {
				save := readyWrite
				withVar(t, &readyWrite, func(path string, data []byte, tag string) error {
					if err := save(path, data, tag); err != nil {
						return err
					}
					var rec readyRecord
					if err := json.Unmarshal(data, &rec); err != nil {
						return err
					}
					if rec.Done {
						closeWindow()
					}
					return nil
				})
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := s.m.Start(ctx, s.i, StartOptions{NoBridge: true, bridgeRecovery: true, bridgeBoot: task})
			if at == "handoff" {
				if err != nil || res == nil {
					t.Fatal(err)
				}
				closeWindow()
				withVar(t, &bridgeGuestIDHook, func(*Manager, context.Context, int, bool) string { return "" })
				_, err = s.m.probeUpdatedBridge(ctx, s.i, res.qemu)
			}
			if err != errBootClosing || ctx.Err() != nil {
				t.Fatalf("window close lost at %s: %v", at, err)
			}
		})
	}
}

// ==================== bridge_test.go ====================
func TestBridgeScriptRejectsRelativeSystemRoot(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	if err := os.MkdirAll(filepath.Join(m.Root.Dir, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.Root.Dir, "tools", bridgeScriptName), []byte("# test"), 0o644); err != nil {
		t.Fatal(err)
	}
	saved := bridgeCommandContext
	t.Cleanup(func() { bridgeCommandContext = saved })
	for _, systemRoot := range []string{"relative", "", `C:Windows`, `\Windows`} {
		t.Run(systemRoot, func(t *testing.T) {
			t.Setenv("SystemRoot", systemRoot)
			called := false
			bridgeCommandContext = func(context.Context, string, ...string) *exec.Cmd {
				called = true
				return exec.Command("missing-powershell.exe")
			}
			run, err := m.runBridgeScript(context.Background(), 1, "verify", false)
			if called {
				t.Fatal("invalid SystemRoot reached PowerShell command creation")
			}
			if errs.CodeOf(err) != errs.Internal {
				t.Fatalf("SystemRoot=%q: error=%v, want internal", systemRoot, err)
			}
			if run.Code != -1 || run.LogFile != "" {
				t.Fatalf("SystemRoot=%q: run=%+v", systemRoot, run)
			}
			if _, err := os.Stat(m.Root.LogsDir()); !os.IsNotExist(err) {
				t.Fatalf("invalid SystemRoot created logs: %v", err)
			}
		})
	}
}

func TestBridgeScriptAbsoluteSystemRootRuns(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	if err := os.MkdirAll(filepath.Join(m.Root.Dir, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.Root.Dir, "tools", bridgeScriptName), []byte("# test"), 0o644); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	systemRoot := testutil.TempDir(t)
	t.Setenv("SystemRoot", systemRoot)
	t.Setenv("MODAVD_TEST_BRIDGE_PROCESS", "1")
	saved := bridgeCommandContext
	t.Cleanup(func() { bridgeCommandContext = saved })
	called := 0
	bridgeCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		called++
		want := filepath.Join(systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if name != want {
			t.Fatalf("PowerShell=%q, want %q", name, want)
		}
		if len(args) != 6 || args[4] != "-Command" || !strings.Contains(args[5], bridgeScriptName) {
			t.Fatalf("PowerShell arguments=%q", args)
		}
		return exec.CommandContext(ctx, exe, "-test.run=^TestBridgeScriptProcess$")
	}
	run, err := m.runBridgeScript(context.Background(), 1, "verify", false)
	if err != nil || called != 1 || run.Code != 0 || run.Last != "bridge test output" {
		t.Fatalf("run=%+v, calls=%d, error=%v", run, called, err)
	}
	out, err := os.ReadFile(run.LogFile)
	if err != nil || strings.TrimSpace(string(out)) != "bridge test output" {
		t.Fatalf("script log=%q, error=%v", out, err)
	}
}

func TestBridgeScriptProcess(t *testing.T) {
	if os.Getenv("MODAVD_TEST_BRIDGE_PROCESS") != "1" {
		return
	}
	fmt.Println("bridge test output")
	os.Exit(0)
}

func TestBridgeScriptWindowsPowerShell(t *testing.T) {
	m := New(managerTestRoot(t, 1), nil)
	if err := os.MkdirAll(filepath.Join(m.Root.Dir, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.Root.Dir, "tools", bridgeScriptName),
		[]byte("Write-Output 'bridge PowerShell output'; exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.Root.LogsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for k := 0; k < 12; k++ {
		mkLog(t, m.Root.LogsDir(), fmt.Sprintf("modavd-bridge-1-20261028-1200%02d.log", k), 1, k)
	}
	run, err := m.runBridgeScript(context.Background(), 1, "verify", false)
	if err != nil || run.Code != 0 || run.Last != "bridge PowerShell output" || run.LogFile == "" {
		t.Fatalf("run=%+v, error=%v", run, err)
	}
	if got, err := managedLogFiles(m.Root.LogsDir()); err != nil || len(got) != 10 {
		t.Fatalf("script did not prune bridge logs: %+v, %v", got, err)
	}
	if _, err := os.Stat(run.LogFile); err != nil {
		t.Fatalf("new script output was removed: %v", err)
	}
}

// TestBridgeLockExcludes: while some process holds an instance's bridge lock (an install, with its stops and cold
// boots), status says busy "bridging", a second bridge action and a delete are refused as busy, and the delete that
// runs afterwards removes the lock file with the others.
func TestBridgeLockExcludes(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	i := 6
	_, err := m.Create(ctx, CreateRequest{filesOnly: true, Index: &i})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	l, ok, err := win.TryLock(m.lockPath(i, "bridge"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	info, err := m.Info(ctx, i)
	if err != nil || info.Busy != "bridging" {
		l.Unlock()
		t.Fatalf("busy = %q, %v", info.Busy, err)
	}
	for _, action := range []string{"install", "uninstall", "verify"} {
		if _, err := m.Bridge(ctx, i, action); errs.CodeOf(err) != errs.Busy {
			l.Unlock()
			t.Fatalf("bridge %s while bridging: %v", action, err)
		}
	}
	if _, err := m.Delete(ctx, i); errs.CodeOf(err) != errs.Busy || !strings.Contains(err.Error(), "正在装卸执行桥") {
		l.Unlock()
		t.Fatalf("delete while bridging: %v", err)
	}
	l.Unlock()

	if _, err := m.Delete(ctx, i); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"start", "stop", "bridge"} {
		if fileOrDirExists(m.lockPath(i, kind)) {
			t.Errorf("%s lock file left after delete", kind)
		}
	}
}

// TestBridgeKeepsWindowMode: modavd bridge brings a running instance back the way it ran, with its window or headless
// (the install's start on an instance without the bridge, the cold boot after an update, the uninstall's last one);
// the boots that only prepare are headless (the uninstall's first cold boot when a second follows; the install's start
// is marked bridgePrep, Start then launches headless); an instance that was off is started headless.
func TestBridgeKeepsWindowMode(t *testing.T) {
	m, i := opsTestInstance(t)
	windowed, _ := startSleeper(t) // a readable command line without -no-window
	headless := win.Process{PID: 4242, Name: "qemu-system-x86_64-headless.exe"}
	findQemu, start, guest, script := bridgeFindQemu, bridgeStart, bridgeGuest, bridgeScript
	t.Cleanup(func() { bridgeFindQemu, bridgeStart, bridgeGuest, bridgeScript = findQemu, start, guest, script })
	ctx := context.Background()
	for _, c := range []struct {
		name      string
		action    string
		installed bool  // the guest runs the bridge
		codes     []int // the script's exit codes, in order (0 after them)
		running   int   // the starts on a running instance (its cold boots)
		off       int   // on one that was off (the first start, then the cold boots)
	}{
		{"install without the bridge", "install", false, nil, 1, 1},
		{"install updating it", "install", true, []int{0}, 1, 2},
		{"uninstall", "uninstall", true, []int{3, 0}, 2, 3},
	} {
		for _, run := range []struct {
			mode   string
			qemu   *win.Process
			window bool
		}{{"windowed", &windowed, true}, {"headless", &headless, false}, {"off", nil, false}} {
			var starts []StartOptions
			bridgeFindQemu = func(*Manager, int) (win.Process, bool, error) {
				if run.qemu == nil {
					return win.Process{}, false, nil
				}
				return *run.qemu, true, nil
			}
			// the instance's qemu is not really there: the stops before the boots find it offline
			bridgeStart = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
				starts = append(starts, opt)
				return &StartResult{}, nil
			}
			bridgeGuest = func(*Manager, context.Context, int) string {
				if c.installed {
					return bridgeProp
				}
				return ""
			}
			n := 0
			bridgeScript = func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
				code := 0
				if n < len(c.codes) {
					code = c.codes[n]
				}
				n++
				return bridgeRun{Code: code, Last: "done"}, nil
			}
			if _, err := m.Bridge(ctx, i, c.action); err != nil {
				t.Fatalf("%s, %s: %v", c.name, run.mode, err)
			}
			want := c.running
			if run.qemu == nil {
				want = c.off
			}
			if len(starts) != want {
				t.Errorf("%s, %s: %d starts, want %d", c.name, run.mode, len(starts), want)
			}
			for k, opt := range starts {
				want := run.window
				if c.action == "uninstall" && run.qemu != nil && k == 0 {
					// the cold boot between the uninstall's two script runs only prepares: headless
					want = false
				}
				if opt.Window != want || opt.Headless {
					t.Errorf("%s, %s: start %d has Window %v Headless %v, want Window %v", c.name, run.mode, k+1,
						opt.Window, opt.Headless, want)
				}
				// the install's start on an instance without the bridge prepares it (Start boots it headless and
				// gives the window back on its last boot)
				if prep := c.action == "install" && !c.installed && run.qemu != nil; opt.bridgePrep != prep {
					t.Errorf("%s, %s: start %d has bridgePrep %v, want %v", c.name, run.mode, k+1, opt.bridgePrep, prep)
				}
			}
		}
	}
}

// TestBridgeGuestHashScript: the guest script names every installed file.
func TestBridgeGuestHashScript(t *testing.T) {
	s := bridgeGuestHashScript(emubridge.PayloadTargets())
	for _, f := range emubridge.PayloadFiles() {
		if !strings.Contains(s, " "+f.Target) {
			t.Errorf("%s not in %q", f.Target, s)
		}
	}
}

// ==================== bridgeboot_windows_test.go ====================
// holdBridgeTask takes the task lock the way the start that owns a task does, and gives back that task.
func holdBridgeTask(t *testing.T, m *Manager, i int, state bridgeBootState) (*bridgeBoot, func()) {
	t.Helper()
	l, err := m.tryInstanceLock(i, bridgeTaskLock, "正在启动")
	if err != nil {
		t.Fatal(err)
	}
	if state.Round == "" {
		state.Round = newRound()
	}
	task := m.newBridgeBoot(i, state, nil)
	task.Publish()
	released := false
	release := func() {
		if !released {
			released = true
			task.finish(nil, nil)
			l.Unlock()
		}
	}
	t.Cleanup(release)
	return task, release
}

// In the gap between the task's shutdown and its next launch (no qemu), the instance is a stop target, an external
// stop is busy, the task's own stop goes through, and a delete is busy; once the task ends, nothing is left.
func TestDeleteAndStopDuringBridgeBootGap(t *testing.T) {
	const index = 3
	m := New(managerTestRoot(t, index), nil)
	running := true
	withVar(t, &qemuScan, func([]int) map[int]win.Process {
		if running {
			return map[int]win.Process{index: {PID: 4242}}
		}
		return nil
	})
	boot, release := holdBridgeTask(t, m, index, bridgeBootState{Step: "bridge", SetUp: true})
	if err := boot.restart(); err != nil {
		t.Fatalf("restart with the old boot still running: %v", err)
	}
	running = false // the old boot is down, the next not launched yet

	if targets, err := m.StopTargets(context.Background()); err != nil || !slices.Equal(targets, []int{index}) {
		t.Errorf("stop targets during the restart gap: %v, err=%v", targets, err)
	}
	if _, err := m.Stop(context.Background(), index, StopOptions{}); errs.CodeOf(err) != errs.Busy {
		t.Errorf("stop returned %v during the restart gap, want busy", err)
	}
	ctx := context.WithValue(context.Background(), bridgeBootContextKey{}, boot)
	if res, err := m.Stop(ctx, index, StopOptions{}); err != nil || res.Method != "already_offline" {
		t.Fatalf("internal bridge restart stop: result=%+v err=%v", res, err)
	}
	if _, err := m.Delete(context.Background(), index); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("delete returned %v during the restart gap, want busy", err)
	}
	if _, ok := m.readBridgeBoot(index); !ok {
		t.Fatal("active bridge boot state was lost")
	}

	release()
	if targets, err := m.StopTargets(context.Background()); err != nil || len(targets) != 0 {
		t.Errorf("stop targets after the task ended: %v, err=%v", targets, err)
	}
	if _, err := m.Delete(context.Background(), index); err != nil {
		t.Fatalf("delete after the task ended: %v", err)
	}
	for _, path := range []string{m.bridgeBootPath(index), m.lockPath(index, bridgeBootLock), m.lockPath(index, bridgeTaskLock)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("stat %s after deletion: got %v, want not exist", path, err)
		}
	}
}

// ModAVD/ModAVD#327 review P1: a task that has not restarted yet (its first boot, the bridge check or script) does not
// hold up a stop, forced or not. The stop holds the restart lock throughout, and the task does not boot the instance
// again afterwards: not while the stop runs (the lock), not after it (no qemu).
func TestStopDuringBridgeTaskBeforeRestart(t *testing.T) {
	const index = 3
	for _, force := range []bool{false, true} {
		m := New(managerTestRoot(t, index), nil)
		running := true
		withVar(t, &qemuScan, func([]int) map[int]win.Process {
			if running {
				return map[int]win.Process{index: {PID: 4242}}
			}
			return nil
		})
		task, release := holdBridgeTask(t, m, index, bridgeBootState{Step: "tune", Done: progressTune})
		var duringStop error
		fake := &stopFake{adbState: "device", syncOK: true}
		fake.onSync = func() {
			if !m.lockHeld(index, bridgeBootLock) {
				t.Errorf("force=%v: the stop does not hold the restart lock", force)
			}
			if duringStop == nil {
				duringStop = task.restart()
			}
		}
		withVar(t, &stopOpsOf, func(*Manager, context.Context, int, win.Process) stopOps { return fake.ops() })

		prepared := false
		res, err := m.Stop(context.Background(), index, StopOptions{Force: force, BeforeShutdown: func() {
			if prepared || !m.lockHeld(index, "stop") || !m.lockHeld(index, bridgeBootLock) {
				t.Fatal("prepare must run once under both locks")
			}
			prepared = true
		}})
		if !prepared || err != nil || res.Method == "already_offline" || len(fake.calls) == 0 {
			t.Fatalf("force=%v: stop during the task's first boot: result=%+v err=%v calls=%v", force, res, err, fake.calls)
		}
		if errs.CodeOf(duringStop) != errs.Canceled || task.State().Restarting {
			t.Errorf("force=%v: restart while the stop runs: %v, restarting %v", force, duringStop, task.State().Restarting)
		}
		running = false
		if err := task.restart(); errs.CodeOf(err) != errs.Canceled || task.State().Restarting {
			t.Errorf("force=%v: restart after the stop: %v, restarting %v", force, err, task.State().Restarting)
		}
		if state, ok := m.readBridgeBoot(index); !ok || state.Restarting {
			t.Errorf("force=%v: task state after the refused restart: %+v %v", force, state, ok)
		}
		// the refused restart keeps no lock, and a task that is not restarting is no stop target without qemu (a manager
		// update does not wait on it)
		if m.lockHeld(index, bridgeBootLock) {
			t.Errorf("force=%v: the refused restart kept the restart lock", force)
		}
		if targets, err := m.StopTargets(context.Background()); err != nil || len(targets) != 0 {
			t.Errorf("force=%v: stop targets with the task's first boot stopped: %v, err=%v", force, targets, err)
		}
		release()
		if m.lockHeld(index, bridgeBootLock) || m.lockHeld(index, bridgeTaskLock) {
			t.Errorf("force=%v: a lock outlived the task", force)
		}
	}
}

// Each place that restarts for the bridge (an update, an install round, the last boot with the window) gives up when
// the instance was stopped meanwhile: the start ends canceled, and the instance is not booted again (no bridgeStart).
// Fake adb, fake hooks, temporary root.
func TestBridgeRestartsGiveUpAfterAStop(t *testing.T) {
	m, i := opsTestInstance(t)
	startFakePrivateServer(t, m)
	t.Setenv(fakeAdbEnv, "client")
	t.Setenv(fakeAdbLogEnv, filepath.Join(testutil.TempDir(t), "adb.log"))
	t.Setenv(fakeAdbForegroundEnv, "top: topResumedActivity=null\nhome: de.jrpie.android.launcher/de.jrpie.android.launcher.ui.HomeActivity")
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}
	restarts := 0
	withVar(t, &bridgeStart, func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		restarts++
		return &StartResult{Launched: true}, nil
	})
	withVar(t, &bridgeScript, func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
		return bridgeRun{Code: 0, Last: "updated"}, nil
	})
	withVar(t, &bridgeGuestIDHook, func(*Manager, context.Context, int, bool) string {
		if restarts != 0 {
			return m.bridgePayloadID()
		}
		return oldBridgeID
	})
	withVar(t, &installerXOutdatedHook, func(*Manager, context.Context, int) bool { return false })
	withVar(t, &installerXInstallHook, func(*Manager, context.Context, int) (bool, error) { return false, nil })
	withVar(t, &bridgeGuest, func(*Manager, context.Context, int) string { return "libndk_translation.so" })
	running := true
	withVar(t, &qemuScan, func([]int) map[int]win.Process {
		if running {
			return map[int]win.Process{i: {PID: 4242}}
		}
		return nil
	})
	// the task's own shutdowns (no emulator behind PID 4242)
	withVar(t, &stopOpsOf, func(*Manager, context.Context, int, win.Process) stopOps {
		return (&stopFake{adbState: "device", syncOK: true}).ops()
	})
	paths := map[string]func(context.Context, StartOptions) (*StartResult, error){
		"update": func(ctx context.Context, opt StartOptions) (*StartResult, error) {
			return m.updateBridgeLocked(ctx, i, opt, bridgeUpdateFixture(t, m, i))
		},
		"install": func(ctx context.Context, opt StartOptions) (*StartResult, error) {
			return m.installBridge(ctx, i, opt, &StartResult{Launched: true}, bridgeInstallRounds)
		},
		"window": func(ctx context.Context, opt StartOptions) (*StartResult, error) {
			opt.Window = true
			return m.afterStartBridge(ctx, i, opt, false, &StartResult{Launched: true})
		},
	}
	for name, run := range paths {
		for _, stop := range []string{"under way", "over"} {
			task, release := holdBridgeTask(t, m, i, bridgeBootState{Step: readyStepBoot, SetUp: true})
			running = true
			var stopLock interface{ Unlock() }
			if stop == "under way" {
				l, ok, err := m.tryOperationLock(i, bridgeBootLock)
				if err != nil || !ok {
					t.Fatalf("%s: the stop's lock: %v %v", name, ok, err)
				}
				stopLock = l
			} else {
				running = false
			}
			restarts = 0
			ctx := context.WithValue(context.Background(), bridgeBootContextKey{}, task)
			res, err := run(ctx, StartOptions{bridgeBoot: task})
			if errs.CodeOf(err) != errs.Canceled || res != nil || restarts != 0 || task.State().Restarting {
				t.Errorf("%s, stop %s: %+v %v, %d restarts, restarting %v", name, stop, res, err, restarts, task.State().Restarting)
			}
			if stopLock != nil {
				stopLock.Unlock()
			}
			release()
		}
	}
	// the same with nobody stopping it: each restarts
	running = true
	for name, run := range paths {
		task, release := holdBridgeTask(t, m, i, bridgeBootState{Step: readyStepBoot, SetUp: true})
		restarts = 0
		ctx := context.WithValue(context.Background(), bridgeBootContextKey{}, task)
		if _, err := run(ctx, StartOptions{bridgeBoot: task}); err != nil || restarts == 0 || !task.State().Restarting {
			t.Errorf("%s without a stop: %v, %d restarts", name, err, restarts)
		}
		release()
	}
}

// From the task's restart until it ends, an external stop is busy, forced or not, and does not reach the emulator; the
// task's own stop goes through. Once the task ends, a stop holds the restart lock through its whole shutdown again.
func TestStopBusyWhileBridgeTaskRestarts(t *testing.T) {
	const index = 3
	m := New(managerTestRoot(t, index), nil)
	withVar(t, &qemuScan, func([]int) map[int]win.Process {
		return map[int]win.Process{index: {PID: 4242}}
	})
	fake := &stopFake{adbState: "device", syncOK: true}
	withVar(t, &stopOpsOf, func(*Manager, context.Context, int, win.Process) stopOps {
		return fake.ops()
	})
	boot, release := holdBridgeTask(t, m, index, bridgeBootState{Step: readyStepBoot, Done: progressIme, SetUp: true})
	if err := boot.restart(); err != nil {
		t.Fatal(err)
	}

	for _, force := range []bool{false, true} {
		opt := StopOptions{Force: force, BeforeShutdown: func() { t.Fatal("busy stop canceled the start") }}
		if _, err := m.Stop(context.Background(), index, opt); errs.CodeOf(err) != errs.Busy {
			t.Errorf("external stop with force=%v returned %v, want busy", force, err)
		}
	}
	if len(fake.calls) != 0 {
		t.Errorf("external stop reached the emulator: %v", fake.calls)
	}
	ctx := context.WithValue(context.Background(), bridgeBootContextKey{}, boot)
	if res, err := m.Stop(ctx, index, StopOptions{}); err != nil || res.Method != "graceful" {
		t.Fatalf("internal bridge restart stop: result=%+v err=%v", res, err)
	}
	// a second round of the install restarts again with the lock it has
	if err := boot.restart(); err != nil {
		t.Fatalf("second restart of the same task: %v", err)
	}
	release()
	fake.onGraceful = func() {
		if !m.lockHeld(index, bridgeBootLock) {
			t.Error("startup can acquire the bridge boot lock before shutdown finishes")
		}
	}
	if res, err := m.Stop(context.Background(), index, StopOptions{}); err != nil || res.Method != "graceful" {
		t.Fatalf("stop after the task released its lock: result=%+v err=%v", res, err)
	}
}

// ModAVD/ModAVD#327 review P1: the task's one bar. The first boot keeps its own values (no squeeze into the first
// half); its "done" only holds the bar; the bridge's step holds it too; a restart moves on and the boot after it
// spreads over what is left; 100 % only at the end, and the bar never goes back.
func TestBridgeTaskProgressIsOneBar(t *testing.T) {
	const index = 3
	m := New(managerTestRoot(t, index), nil)
	withVar(t, &qemuScan, func([]int) map[int]win.Process {
		return map[int]win.Process{index: {PID: 4242}}
	})
	// what one boot reports (start.go), in order
	boot := []Progress{
		{Step: "launch", Done: progressLaunch}, {Step: "boot", Done: bootProgressFrom}, {Step: "boot", Done: 350},
		{Step: "boot", Done: progressBooted}, {Step: "vulkan_fix", Done: progressVulkanFix},
		{Step: "tune", Done: progressTune}, {Step: "ime", Done: progressIme}, {Step: "done", Done: progressTotal},
	}
	check := func(t *testing.T, seen []Progress) {
		t.Helper()
		for k, p := range seen {
			if p.Total != progressTotal || k > 0 && p.Done < seen[k-1].Done {
				t.Errorf("event %d %+v after %+v: the bar went back", k, p, seen[max(k-1, 0)])
			}
			if p.Done >= progressTotal && (k != len(seen)-1 || p.Step != "done") {
				t.Errorf("event %d %+v: 100 %% before the task is done", k, p)
			}
		}
		if last := seen[len(seen)-1]; last.Step != "done" || last.Done != progressTotal {
			t.Errorf("last event %+v, want done at 100 %%", last)
		}
	}

	t.Run("no restart", func(t *testing.T) {
		var seen []Progress
		task, release := holdBridgeTask(t, m, index, bridgeBootState{Step: "launch"})
		task.Forward(func(p Progress) { seen = append(seen, p) })
		for _, p := range boot {
			p.Total = progressTotal
			task.Progress(p)
		}
		want := []Progress{
			{Step: "launch", Done: progressLaunch}, {Step: "boot", Done: bootProgressFrom}, {Step: "boot", Done: 350},
			{Step: "boot", Done: progressBooted}, {Step: "vulkan_fix", Done: progressVulkanFix},
			{Step: "tune", Done: progressTune}, {Step: "ime", Done: progressIme}, {Step: readyStepBoot, Done: progressIme},
		}
		if len(seen) != len(want) {
			t.Fatalf("events %+v", seen)
		}
		for k := range want {
			if seen[k].Step != want[k].Step || seen[k].Done != want[k].Done {
				t.Errorf("event %d: %+v, want step %s at %d", k, seen[k], want[k].Step, want[k].Done)
			}
		}
		if state, ok := m.readBridgeBoot(index); !ok || !state.SetUp || state.Restarting || state.Done != progressIme {
			t.Errorf("state after the first boot: %+v %v", state, ok)
		}
		task.finish(&StartResult{TotalSeconds: 1}, nil)
		check(t, seen)
		release()
	})

	t.Run("restarts", func(t *testing.T) {
		var seen []Progress
		task, release := holdBridgeTask(t, m, index, bridgeBootState{Step: "launch"})
		task.Forward(func(p Progress) { seen = append(seen, p) })
		for _, p := range boot {
			p.Total = progressTotal
			task.Progress(p)
		}
		task.Progress(Progress{Step: "bridge", Done: 0, Total: progressTotal})
		if last := seen[len(seen)-1]; last.Step != "bridge" || last.Done != progressIme {
			t.Errorf("the bridge's step: %+v, want the bar held at %d", last, progressIme)
		}
		for round := 1; round <= 2; round++ {
			before := seen[len(seen)-1].Done
			if err := task.restart(); err != nil {
				t.Fatal(err)
			}
			from := seen[len(seen)-1]
			if from.Step != "bridge-restart" || from.Done <= before {
				t.Errorf("round %d: restart %+v after %d", round, from, before)
			}
			for _, p := range boot {
				p.Total = progressTotal
				task.Progress(p)
				if got := seen[len(seen)-1]; (p.Step == "launch" || p.Step == "boot") && got.Step != "bridge-restart" {
					t.Errorf("round %d: %s of the boot after the restart reads %q", round, p.Step, got.Step)
				}
			}
			if got := seen[len(seen)-1]; got.Step != readyStepBoot || got.Done <= from.Done || got.Done >= progressTotal {
				t.Errorf("round %d: the boot after the restart ended at %+v (from %d)", round, got, from.Done)
			}
		}
		state, ok := m.readBridgeBoot(index)
		if !ok || !state.Restarting || state.Done != seen[len(seen)-1].Done {
			t.Errorf("state after the restarts: %+v %v", state, ok)
		}
		task.finish(&StartResult{TotalSeconds: 1}, nil)
		check(t, seen)
		release()
	})

	// ModAVD/ModAVD#383: a first boot known to be followed by the bridge's install and a restart (a headless prep boot)
	// spreads over the first half only, so the boot after the restart has room; the bar still never goes back.
	t.Run("a prep boot leaves room for the restart", func(t *testing.T) {
		var seen []Progress
		task, release := holdBridgeTask(t, m, index, bridgeBootState{Step: "launch"})
		task.Prepare(true)
		task.Forward(func(p Progress) { seen = append(seen, p) })
		for _, p := range boot {
			p.Total = progressTotal
			task.Progress(p)
		}
		if last := seen[len(seen)-1]; last.Step != readyStepBoot || last.Done != progressIme*emubridge.PrepShare/progressTotal {
			t.Errorf("the prep boot ended at %+v, want %d", last, progressIme*emubridge.PrepShare/progressTotal)
		}
		for _, p := range seen {
			if p.Done >= emubridge.PrepShare {
				t.Errorf("prep boot event %+v past its share %d", p, emubridge.PrepShare)
			}
		}
		task.Progress(Progress{Step: "bridge", Total: progressTotal})
		if err := task.restart(); err != nil {
			t.Fatal(err)
		}
		from := seen[len(seen)-1].Done
		for _, p := range boot {
			p.Total = progressTotal
			task.Progress(p)
		}
		if end := seen[len(seen)-1].Done; end-from < 300 {
			t.Errorf("the boot after the restart moved the bar from %d to %d only", from, end)
		}
		task.finish(&StartResult{TotalSeconds: 1}, nil)
		check(t, seen)
		release()
	})

	t.Run("a step that says 100 is not the task's end", func(t *testing.T) {
		var seen []Progress
		task, release := holdBridgeTask(t, m, index, bridgeBootState{Step: "launch"})
		task.Forward(func(p Progress) { seen = append(seen, p) })
		task.Progress(Progress{Step: readyStepSDCard, Done: progressTotal, Total: progressTotal})
		if len(seen) != 1 || seen[0].Done != progressTotal-1 || seen[0].Step != readyStepSDCard {
			t.Errorf("events %+v, want %s held at %d", seen, readyStepSDCard, progressTotal-1)
		}
		release()
	})

	t.Run("a failed task never reaches 100", func(t *testing.T) {
		var seen []Progress
		task, release := holdBridgeTask(t, m, index, bridgeBootState{Step: "launch"})
		task.Forward(func(p Progress) { seen = append(seen, p) })
		task.Progress(Progress{Step: "launch", Done: progressLaunch, Total: progressTotal})
		task.finish(nil, errs.New(errs.Canceled, "已取消"))
		if len(seen) != 1 || seen[0].Done >= progressTotal {
			t.Errorf("events %+v", seen)
		}
		release()
	})
}

// status during a task: its first boot reads as without one (the setup's own step and percentage, ModAVD/ModAVD#327
// review); once that boot is set up it is starting until the task ends, on the task's bar, with or without qemu.
func TestStatusOfBridgeTask(t *testing.T) {
	setCap(t, time.Hour)
	fakeClock(t, 3_000_000)
	m, i := opsTestInstance(t)
	q := win.Process{PID: 4242, Created: 1_000_500}
	withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) { return true, testBootA, false })
	putRecord(t, m, i, q, func(r *readyRecord) { r.BootID, r.Step, r.Percent = testBootA, "tune", 40 })
	unlock := lockStart(t, m, i)
	task, release := holdBridgeTask(t, m, i, bridgeBootState{Step: "tune", Done: progressTune})

	if in := infoOf(t, m, i, &q); in.Status != StatusStarting || in.SetupStep != "tune" || in.SetupProgress != 40 {
		t.Errorf("the task's first boot: %s %q %d, want the setup's own tune at 40", in.Status, in.SetupStep, in.SetupProgress)
	}

	// the first boot is set up (its record done, its start lock gone); the task checks the bridge
	putRecord(t, m, i, q, func(r *readyRecord) { r.BootID, r.Done, r.Step, r.Percent = testBootA, true, "sdcard", 100 })
	unlock()
	task.Progress(Progress{Step: "done", Done: progressTotal, Total: progressTotal})
	if in := infoOf(t, m, i, &q); in.Status != StatusStarting || in.Busy != "starting" || in.SetupStep != readyStepBoot ||
		in.SetupProgress != progressTune*100/progressTotal {
		t.Errorf("the first boot set up, the task goes on: %+v", in)
	}
	task.Progress(Progress{Step: "bridge", Total: progressTotal})
	if in := infoOf(t, m, i, &q); in.Status != StatusStarting || in.SetupStep != "bridge" {
		t.Errorf("the bridge's step: %s %q", in.Status, in.SetupStep)
	}
	withVar(t, &qemuScan, func([]int) map[int]win.Process { return map[int]win.Process{i: q} })
	if err := task.restart(); err != nil {
		t.Fatal(err)
	}
	if in := infoOf(t, m, i, nil); in.Status != StatusStarting || in.Busy != "starting" || in.SetupStep != "bridge-restart" ||
		in.SetupProgress != task.State().Done*100/progressTotal || in.Running || in.BootProgress != task.State().Done {
		t.Errorf("between the boots: %+v", in)
	}
	release()
	if in := infoOf(t, m, i, nil); in.Status != StatusOffline || in.SetupStep != "" || in.Busy != "" || in.BootProgress != 0 {
		t.Errorf("after the task: %+v", in)
	}
}

// ModAVD/ModAVD#327 review P1, through the real Start (fake adb, fake qemu, temporary root): a start that wants the
// execution bridge (x86_64, the default) is one task, but its boot keeps its own progress values (not squeezed into the
// first half of the bar); the boot's end only holds the bar, and 100 % comes once, when the task is over. Meanwhile
// status says what the setup says, and nothing is left afterwards.
func TestStartBridgeTaskKeepsBootProgress(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.owedMarker()
	var seen []Progress
	var atTune InstanceInfo
	taskAtTune, restartLockAtTune := false, false
	// the moment the boot is recorded as set up (status reads online from then on without a task): the task must already
	// speak for the instance, or status reads online for a moment before the task goes on (the bridge's check, a restart)
	doneWrites, taskSetUpAtDone := 0, false
	savedWrite := readyWrite
	t.Cleanup(func() { readyWrite = savedWrite })
	readyWrite = func(path string, data []byte, tag string) error {
		var rec readyRecord
		if json.Unmarshal(data, &rec) == nil && rec.Done {
			doneWrites++
			task, ok := s.m.readBridgeBoot(s.i)
			taskSetUpAtDone = ok && task.SetUp
		}
		return savedWrite(path, data, tag)
	}
	res, err := s.m.Start(context.Background(), s.i, StartOptions{Timeout: time.Minute, Progress: func(p Progress) {
		seen = append(seen, p)
		if p.Step == "tune" {
			if in, err := s.m.Info(context.Background(), s.i); err == nil {
				atTune = *in
			}
			_, taskAtTune = s.m.readBridgeBoot(s.i)
			// what a stop now finds: nothing that makes it busy
			restartLockAtTune = s.m.lockHeld(s.i, bridgeBootLock)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !taskAtTune {
		t.Fatal("the start had no bridge task (does the test instance want the bridge?)")
	}
	if restartLockAtTune {
		t.Error("the restart lock is held during the first boot: a stop would be busy for the whole start")
	}
	if doneWrites == 0 || !taskSetUpAtDone {
		t.Errorf("the setup was recorded done (%d writes) before the task said starting (set up %v): status reads online in between",
			doneWrites, taskSetUpAtDone)
	}
	tune := slices.IndexFunc(seen, func(p Progress) bool { return p.Step == "tune" })
	if tune < 0 || seen[tune].Done != progressTune {
		t.Errorf("tune: %+v, want the boot's own %d", seen, progressTune)
	}
	n := len(seen)
	if n < 3 || seen[n-1].Step != "done" || seen[n-1].Done != progressTotal ||
		seen[n-2].Step != readyStepBoot || seen[n-2].Done != seen[n-3].Done {
		t.Errorf("the end: %+v, want the boot's end held, then done at 100 %%", seen)
	}
	for k, p := range seen {
		if k > 0 && p.Done < seen[k-1].Done || p.Done >= progressTotal && k != n-1 {
			t.Errorf("event %d %+v of %+v", k, p, seen)
		}
	}
	if atTune.Status != StatusStarting || atTune.SetupStep != "tune" || atTune.SetupProgress <= 0 ||
		atTune.SetupProgress > readyAfterBootMax {
		t.Errorf("status at tune: %+v", atTune)
	}
	// ModAVD/ModAVD#383: status (the viewer's boot screen) shows the very bar the caller got
	if atTune.BootProgress != seen[tune].Done {
		t.Errorf("status bar at tune %d, the caller's %d", atTune.BootProgress, seen[tune].Done)
	}
	if res.Instance.Status != StatusOnline {
		t.Errorf("result: %+v", res.Instance)
	}
	if _, err := os.Stat(s.m.bridgeBootPath(s.i)); !os.IsNotExist(err) || s.m.lockHeld(s.i, bridgeTaskLock) ||
		s.m.lockHeld(s.i, bridgeBootLock) {
		t.Errorf("the task left something behind: %v", err)
	}
	if in := infoOf(t, s.m, s.i, &s.q); in.Status != StatusOnline || in.Busy != "" || in.SetupStep != "" {
		t.Errorf("after the start: %+v", in)
	}
}

// A task outlives nothing: a start finds the state of a task whose lock nobody holds as no task, and status reads
// the instance as it is.
func TestBridgeTaskStateNeedsItsLock(t *testing.T) {
	const index = 3
	m := New(managerTestRoot(t, index), nil)
	task := m.newBridgeBoot(index, bridgeBootState{Round: newRound(), Step: "bridge", SetUp: true}, nil)
	task.Publish()
	if _, ok := m.readBridgeBoot(index); ok {
		t.Error("a task nobody holds counts")
	}
	withVar(t, &qemuScan, func([]int) map[int]win.Process { return nil })
	if info, err := m.Info(context.Background(), index); err != nil || info.Status != StatusOffline || info.SetupStep != "" {
		t.Errorf("status with a task left behind: %+v %v", info, err)
	}
}

// ==================== bridgegames_windows_test.go ====================
// The tests of setupBridgeGames as a whole. Windows only: the root with its fake adb server (portPlanRoot) is. What it
// decides is in the functions bridgegames_test.go tests on every host.

const gateBridge = "[ro.dalvik.vm.native.bridge]: [libmodavd_bridge.so]\n"

// setupBridgeGames against a guest answered in this process: the getprops in turn (out, exit code), every su script
// recorded. It returns the scripts and its lines of the log, any level.
func runSetupBridgeGames(t *testing.T, cfg *avd.Ini, settings instsettings.Settings, getprops [][2]string) (scripts, msgs []string) {
	t.Helper()
	return runSetupBridgeGamesSu(t, cfg, settings, getprops, nil)
}

// runSetupBridgeGamesSu is runSetupBridgeGames with the su scripts answered in turn too (out, and "" for exit code 0 or
// anything else for 1); past the end of sus, or with sus nil, a script goes through with no output.
func runSetupBridgeGamesSu(t *testing.T, cfg *avd.Ini, settings instsettings.Settings, getprops, sus [][2]string) (scripts, msgs []string) {
	t.Helper()
	r, _ := portPlanRoot(t)
	logs := &allLines{}
	m := New(r, logx.New(logs.sink))
	n := 0
	m.ADB.Exec = func(_ context.Context, args []string, stdout, _ io.Writer) int {
		cmd := args[len(args)-1]
		switch {
		case cmd == "getprop":
			if n >= len(getprops) {
				t.Errorf("getprop #%d: not expected", n+1)
				return 1
			}
			g := getprops[n]
			n++
			fmt.Fprint(stdout, g[0])
			if g[1] != "" {
				return 1
			}
		case strings.HasPrefix(cmd, "su 0 "):
			k := len(scripts)
			scripts = append(scripts, cmd)
			if k < len(sus) {
				fmt.Fprint(stdout, sus[k][0])
				if sus[k][1] != "" {
					return 1
				}
			}
		}
		return 0
	}
	inst := &avd.Instance{Index: 2, Name: "mas_2", Config: cfg}
	m.setupBridgeGames(context.Background(), inst, settings)
	if n != len(getprops) {
		t.Errorf("%d getprops, want %d", n, len(getprops))
	}
	for _, l := range logs.lines {
		if strings.Contains(l, "执行桥游戏名单") {
			msgs = append(msgs, l)
		}
	}
	return scripts, msgs
}

// bridgeGamesFile is the settings of a modavd.toml whose [guest] has the line bridge_games = <list>.
func bridgeGamesFile(t *testing.T, list string) instsettings.Settings {
	t.Helper()
	dir := t.TempDir()
	writeSettingsFile(t, dir, "[guest]\nbridge_games = "+list+"\n")
	s, warns := instsettings.Load(dir, func(string) string { return "" })
	if len(warns) != 0 {
		t.Fatalf("settings: %q", warns)
	}
	return s
}

// gateProps is getprop's lines of modavd.gate.managed = 1 and the packages on.
func gateProps(on ...string) string {
	out := "[modavd.gate.managed]: [1]\n"
	for _, pkg := range on {
		out += "[modavd.gate.on." + pkg + "]: [1]\n"
	}
	return out
}

// auto on an instance with the bridge: every recommended package, then the switch; the log names it auto, in the
// summary's words, and says written, not taken effect.
func TestSetupBridgeGamesAuto(t *testing.T) {
	settings := instsettings.Defaults()
	if len(settings.BridgeGames) != 8 {
		t.Fatalf("auto list %q", settings.BridgeGames)
	}
	scripts, msgs := runSetupBridgeGames(t, avd.NewIni(), settings, [][2]string{
		{gateBridge, ""},
		{gateBridge + gateProps(settings.BridgeGames...), ""},
	})
	var cmds []string
	for _, pkg := range settings.BridgeGames {
		cmds = append(cmds, "setprop modavd.gate.on."+pkg+" 1")
	}
	want := "su 0 sh -c '" + strings.Join(append(cmds, "setprop modavd.gate.managed 1"), " && ") + "'"
	if !reflect.DeepEqual(scripts, []string{want}) {
		t.Errorf("scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0],
		"实例 2 执行桥游戏名单已写进客体属性: auto（阴阳师（7 个渠道包）、如鸢国服）（") {
		t.Errorf("log %q", msgs)
	}
	// the next start of the same boot: all set already, nothing written, the same line
	scripts, msgs = runSetupBridgeGames(t, avd.NewIni(), settings, [][2]string{{gateBridge + gateProps(settings.BridgeGames...), ""}})
	if len(scripts) != 0 || len(msgs) != 1 || !strings.Contains(msgs[0], "名单已写进客体属性: auto（") {
		t.Errorf("again: %q %q", scripts, msgs)
	}
}

// A list written in the file replaces the recommended one: what an earlier start of this boot turned on and the list
// no longer has goes to 0.
func TestSetupBridgeGamesPinned(t *testing.T) {
	// the switch is on already (an earlier start of this boot, or an instance taken over): off first, read back, then on
	scripts, msgs := runSetupBridgeGames(t, avd.NewIni(), bridgeGamesFile(t, `["com.hypergryph.arknights"]`), [][2]string{
		{gateBridge + gateProps("com.netease.onmyoji"), ""},
		{gateBridge + gateProps() + "[modavd.gate.on.com.netease.onmyoji]: [0]\n", ""},
		{gateBridge + gateProps("com.hypergryph.arknights") + "[modavd.gate.on.com.netease.onmyoji]: [0]\n", ""},
	})
	if !reflect.DeepEqual(scripts, []string{
		"su 0 sh -c 'setprop modavd.gate.on.com.netease.onmyoji 0'",
		"su 0 sh -c 'setprop modavd.gate.on.com.hypergryph.arknights 1'"}) {
		t.Errorf("scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], `名单已写进客体属性: 固定为 ["com.hypergryph.arknights"]（modavd.toml 第 2 行）（`) {
		t.Errorf("log %q", msgs)
	}
	// [] is managed with nothing on: no app gets the bridge, not the built-in list
	scripts, msgs = runSetupBridgeGames(t, avd.NewIni(), bridgeGamesFile(t, "[]"), [][2]string{
		{gateBridge, ""},
		{gateBridge + gateProps(), ""},
	})
	if !reflect.DeepEqual(scripts, []string{"su 0 sh -c 'setprop modavd.gate.managed 1'"}) {
		t.Errorf("[]: scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "固定为 []（modavd.toml 第 2 行）（名单是空的：执行桥认这些属性的话，之后启动的应用都不走执行桥）") {
		t.Errorf("[]: log %q", msgs)
	}
}

// Without the bridge nothing is set; only a list somebody wrote is a warning. A native ARM64 guest is not asked at all.
func TestSetupBridgeGamesNoBridge(t *testing.T) {
	const stock = "[ro.dalvik.vm.native.bridge]: [libndk_translation.so]\n"
	if scripts, msgs := runSetupBridgeGames(t, avd.NewIni(), instsettings.Defaults(), [][2]string{{stock, ""}}); len(scripts)+len(msgs) != 0 {
		t.Errorf("auto: %q %q", scripts, msgs)
	}
	if scripts, msgs := runSetupBridgeGames(t, avd.NewIni(), bridgeGamesFile(t, "[]"), [][2]string{{stock, ""}}); len(scripts)+len(msgs) != 0 {
		t.Errorf("[]: %q %q", scripts, msgs)
	}
	scripts, msgs := runSetupBridgeGames(t, avd.NewIni(), bridgeGamesFile(t, `["com.a.b"]`), [][2]string{{"", ""}})
	if len(scripts) != 0 || !reflect.DeepEqual(msgs, []string{"实例 2 执行桥游戏名单（com.a.b）不起作用：实例没装执行桥（没有原生桥）"}) {
		t.Errorf("pinned: %q %q", scripts, msgs)
	}
	arm := avd.NewIni()
	arm.Set("abi.type", "arm64-v8a")
	if scripts, msgs := runSetupBridgeGames(t, arm, bridgeGamesFile(t, `["com.a.b"]`), nil); len(scripts)+len(msgs) != 0 {
		t.Errorf("arm64: %q %q", scripts, msgs)
	}
}

// A script that fails (a setprop did, and those after it did not run): one warning with what su said, and no read-back
// that could call it written.
func TestSetupBridgeGamesScriptFails(t *testing.T) {
	r, _ := portPlanRoot(t)
	logs := &allLines{}
	m := New(r, logx.New(logs.sink))
	getprops, scripts := 0, 0
	m.ADB.Exec = func(_ context.Context, args []string, stdout, _ io.Writer) int {
		switch cmd := args[len(args)-1]; {
		case cmd == "getprop":
			getprops++
			fmt.Fprint(stdout, gateBridge)
		case strings.HasPrefix(cmd, "su 0 "):
			scripts++
			fmt.Fprint(stdout, "setprop: failed to set property")
			return 1
		}
		return 0
	}
	m.setupBridgeGames(context.Background(), &avd.Instance{Index: 2, Name: "mas_2", Config: avd.NewIni()}, instsettings.Defaults())
	if getprops != 1 || scripts != 1 || !reflect.DeepEqual(logs.lines, []string{"实例 2 执行桥游戏名单没设上: setprop: failed to set property"}) {
		t.Errorf("%d getprops, %d scripts, log %q", getprops, scripts, logs.lines)
	}
}

// A list changed from A to B on a running instance (the switch is on already): a step that fails never leaves A and B
// both on, is tried again once in all, and the warning says what the guest has now, as read back.
func TestSetupBridgeGamesSwitchFails(t *testing.T) {
	const a, b, c = "com.a.a", "com.b.b", "com.c.c"
	settings := bridgeGamesFile(t, `["com.b.b", "com.c.c"]`)
	const offA = "su 0 sh -c 'setprop modavd.gate.on.com.a.a 0'"
	const onBC = "su 0 sh -c 'setprop modavd.gate.on.com.b.b 1 && setprop modavd.gate.on.com.c.c 1'"
	const onC = "su 0 sh -c 'setprop modavd.gate.on.com.c.c 1'"
	fail := [2]string{"setprop: failed to set property", "1"}

	// turning A off fails, and again: B is never written, the guest keeps A (a part of the old list, not A+B)
	scripts, msgs := runSetupBridgeGamesSu(t, avd.NewIni(), settings,
		[][2]string{{gateBridge + gateProps(a), ""}, {gateBridge + gateProps(a), ""}, {gateBridge + gateProps(a), ""}},
		[][2]string{fail, fail})
	if !reflect.DeepEqual(scripts, []string{offA, offA}) || !reflect.DeepEqual(msgs, []string{
		"实例 2 执行桥游戏名单没改完（实例在运行，试了两次）: setprop: failed to set property；要的 com.b.b、com.c.c，读回 modavd.gate.managed=1、客体里现在名单里的 com.a.a"}) {
		t.Errorf("off fails: %q %q", scripts, msgs)
	}

	// the first try of turning A off fails, the second goes through; then B and C on: retried once, so it gets there
	scripts, msgs = runSetupBridgeGamesSu(t, avd.NewIni(), settings,
		[][2]string{{gateBridge + gateProps(a), ""}, {gateBridge + gateProps(a), ""}, {gateBridge + gateProps(), ""}, {gateBridge + gateProps(b, c), ""}},
		[][2]string{fail})
	if !reflect.DeepEqual(scripts, []string{offA, offA, onBC}) || len(msgs) != 1 || !strings.Contains(msgs[0], "名单已写进客体属性: 固定为") {
		t.Errorf("off fails once: %q %q", scripts, msgs)
	}

	// A goes off; turning B and C on stops half way, twice (no retry left after the one used): the guest has B, not A
	scripts, msgs = runSetupBridgeGamesSu(t, avd.NewIni(), settings,
		[][2]string{{gateBridge + gateProps(a), ""}, {gateBridge + gateProps(), ""}, {gateBridge + gateProps(b), ""}, {gateBridge + gateProps(b), ""}},
		[][2]string{{"", ""}, fail, fail})
	if !reflect.DeepEqual(scripts, []string{offA, onBC, onC}) || !reflect.DeepEqual(msgs, []string{
		"实例 2 执行桥游戏名单没改完（实例在运行，试了两次）: setprop: failed to set property；要的 com.b.b、com.c.c，读回 modavd.gate.managed=1、客体里现在名单里的 com.b.b"}) {
		t.Errorf("on fails: %q %q", scripts, msgs)
	}

	// su says it went through but the read-back does not have it (A still on), twice: what was read back
	scripts, msgs = runSetupBridgeGamesSu(t, avd.NewIni(), settings,
		[][2]string{{gateBridge + gateProps(a), ""}, {gateBridge + gateProps(a), ""}, {gateBridge + gateProps(a), ""}}, nil)
	if !reflect.DeepEqual(scripts, []string{offA, offA}) || !reflect.DeepEqual(msgs, []string{
		"实例 2 执行桥游戏名单没改完（实例在运行，试了两次，写了但读回不对）：要的 com.b.b、com.c.c，读回 modavd.gate.managed=1、客体里现在名单里的 com.a.a"}) {
		t.Errorf("read back wrong: %q %q", scripts, msgs)
	}

	// the read-back after a step fails: not confirmed, no retry, nothing more written
	scripts, msgs = runSetupBridgeGamesSu(t, avd.NewIni(), settings,
		[][2]string{{gateBridge + gateProps(a), ""}, {gateBridge + gateProps(), ""}, {"", "fails"}}, nil)
	if !reflect.DeepEqual(scripts, []string{offA, onBC}) || len(msgs) != 1 ||
		!strings.Contains(msgs[0], "实例 2 执行桥游戏名单改到一半读不回客体属性，没确认客体里现在生效的是哪些") {
		t.Errorf("read back fails: %q %q", scripts, msgs)
	}
}

// A guest that cannot be read: nothing written, a warning; a read-back that fails is not confirmed.
func TestSetupBridgeGamesReadFails(t *testing.T) {
	scripts, msgs := runSetupBridgeGames(t, avd.NewIni(), instsettings.Defaults(), [][2]string{{"", "fails"}})
	if len(scripts) != 0 || len(msgs) != 1 || !strings.Contains(msgs[0], "执行桥游戏名单没设上（读不了客体属性）") {
		t.Errorf("first read: %q %q", scripts, msgs)
	}
	scripts, msgs = runSetupBridgeGames(t, avd.NewIni(), bridgeGamesFile(t, "[]"), [][2]string{{gateBridge, ""}, {"", "fails"}})
	if len(scripts) != 1 || len(msgs) != 1 || !strings.Contains(msgs[0], "写了但读不回客体属性，没确认") {
		t.Errorf("read back: %q %q", scripts, msgs)
	}
}

// ==================== compact_budget_integration_test.go ====================
// Capture the Windows file ID now. os.SameFile lazily reopens the path on
// Windows and would compare the replacement with itself after a rename.
func compactFileID(t *testing.T, path string) [3]uint32 {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(p, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(h)
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		t.Fatal(err)
	}
	return [3]uint32{info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow}
}

// Nonreferenced trailing storage models space left after discarded clusters.
// It gives the existing integration tests (including #56's BackingData) a real
// reason to convert, rather than accidentally testing only the new skip path.
func addCompactGarbage(t *testing.T, overlay string) {
	t.Helper()
	f, err := os.OpenFile(overlay, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := bytes.Repeat([]byte{0x97}, 1<<20)
	for range 32 {
		if _, err := f.Write(b); err != nil {
			f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCompactBudgetRealImages(t *testing.T) {
	sdk := os.Getenv("MODAVD_TEST_SDK_ROOT")
	if sdk == "" {
		t.Skip("set MODAVD_TEST_SDK_ROOT to run real qemu-img compact/skip checks")
	}
	qemuImg := filepath.Join(sdk, "emulator", "qemu-img.exe")
	dir := opsTestTempDir(t)
	// No emulator or adb is started. These roots, SDK and reserved ports belong
	// only to this test, independently of other acceptance sessions.
	meta := `{"adbServerPort":25191,"scriptAdbServerPort":25192,"sdkRoot":` + strconv.Quote(sdk) + `}`
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(meta), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const i = 2
	avdDir := filepath.Join(r.AvdHome(), root.AvdName(i)+".avd")
	if err := os.MkdirAll(avdDir, 0755); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		filepath.Join(r.AvdHome(), root.AvdName(i)+".ini"): "path=" + avdDir + "\n",
		filepath.Join(avdDir, "config.ini"):                "hw.cpu.ncore=4\n",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	qemu := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(qemuImg, args...)
		cmd.Dir = avdDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("qemu-img %v: %v\n%s", args, err, out)
		}
		return out
	}
	backing := filepath.Join(avdDir, userdataBacking)
	overlay := filepath.Join(avdDir, userdataOverlay)
	src := filepath.Join(dir, "source.raw")
	expected := make([]byte, 64<<20)
	inherited := bytes.Repeat([]byte{0x31}, 64<<10)
	overwritten := bytes.Repeat([]byte{0xa5}, 64<<10)
	copy(expected[1<<20:], inherited)
	copy(expected[32<<20:], bytes.Repeat([]byte{0x72}, len(overwritten)))
	if err := os.WriteFile(src, expected, 0600); err != nil {
		t.Fatal(err)
	}
	qemu("convert", "-f", "raw", "-O", "qcow2", src, backing)
	clear(expected)
	copy(expected[32<<20:], overwritten)
	if err := os.WriteFile(src, expected, 0600); err != nil {
		t.Fatal(err)
	}
	qemu("convert", "-f", "raw", "-O", "qcow2", src, overlay)
	qemu("rebase", "-u", "-f", "qcow2", "-F", "qcow2", "-b", userdataBacking, overlay)
	copy(expected[1<<20:], inherited)
	addCompactGarbage(t, overlay)
	backingBefore, err := os.ReadFile(backing)
	if err != nil {
		t.Fatal(err)
	}
	m := New(r, nil)
	ctx := context.Background()
	verify := func(stage string) {
		t.Helper()
		var extents []struct {
			Start, Length int64
			Depth         int
			Data          bool
		}
		if err := json.Unmarshal(qemu("map", "--output=json", overlay), &extents); err != nil {
			t.Fatal(err)
		}
		for _, region := range []struct {
			start int64
			depth int
		}{{1 << 20, 1}, {32 << 20, 0}} {
			found := false
			for _, e := range extents {
				if e.Start <= region.start && e.Start+e.Length >= region.start+65536 && e.Data && e.Depth == region.depth {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s: lost backing depth at %d: %+v", stage, region.start, extents)
			}
		}
		raw := filepath.Join(dir, stage+".raw")
		qemu("convert", "-f", "qcow2", "-O", "raw", overlay, raw)
		guest, err := os.ReadFile(raw)
		if err != nil || !bytes.Equal(guest, expected) {
			t.Fatalf("%s: guest content changed: %v", stage, err)
		}
		b, err := os.ReadFile(backing)
		if err != nil || !bytes.Equal(b, backingBefore) {
			t.Fatalf("%s: backing changed: %v", stage, err)
		}
	}
	verify("before")
	oldIdentity := compactFileID(t, overlay)
	info, err := m.DiskInfo(ctx, i)
	if err != nil {
		t.Fatal(err)
	}
	// Keep diagnostics valid when DiskInfo represents an unavailable size with
	// a pointer. Formatting that pointer with %d prints its address, not bytes.
	infoJSON, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("before: %s", infoJSON)
	res, err := m.DiskCompact(ctx, i)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("rewrite: %+v", res)
	if res.Skipped || res.FreedBytes < 16<<20 || res.OnDiskDeltaBytes != -res.FreedBytes {
		t.Fatalf("did not execute a useful compact: %+v", res)
	}
	newIdentity := compactFileID(t, overlay)
	if oldIdentity == newIdentity {
		t.Fatal("compact did not replace original")
	}
	verify("rewritten")
	beforeSkip, err := os.ReadFile(overlay)
	if err != nil {
		t.Fatal(err)
	}
	res, err = m.DiskCompact(ctx, i)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("repeat: %+v", res)
	afterSkip, err := os.ReadFile(overlay)
	skipIdentity := compactFileID(t, overlay)
	if err != nil || !res.Skipped || res.OnDiskDeltaBytes != 0 || !bytes.Equal(beforeSkip, afterSkip) || newIdentity != skipIdentity {
		t.Fatalf("repeat rewrote original: %+v %v", res, err)
	}
	verify("skipped")
	// check opens the backing chain even on the skip path. A missing backing
	// must remain an error rather than a successful low-benefit result.
	savedBacking := backing + ".saved"
	if err := os.Rename(backing, savedBacking); err != nil {
		t.Fatal(err)
	}
	_, missingErr := m.DiskCompact(ctx, i)
	if err := os.Rename(savedBacking, backing); err != nil {
		t.Fatal(err)
	}
	if missingErr == nil {
		t.Fatal("missing backing accepted on skip path")
	}
	unchanged, err := os.ReadFile(overlay)
	if err != nil || !bytes.Equal(unchanged, afterSkip) {
		t.Fatalf("missing backing modified original: %v", err)
	}
	// Damage a metadata refcount without changing guest clusters. info still
	// opens it, but check must refuse it even though estimated savings are tiny.
	table := binary.BigEndian.Uint64(afterSkip[48:56])
	block := binary.BigEndian.Uint64(afterSkip[table : table+8])
	corrupt := bytes.Clone(afterSkip)
	corrupt[block], corrupt[block+1] = 0, 0
	if err := os.WriteFile(overlay, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	if res, err := m.DiskCompact(ctx, i); err == nil || res != nil {
		t.Fatalf("corrupt low-gain image accepted: %+v %v", res, err)
	}
	afterFailure, err := os.ReadFile(overlay)
	if err != nil || !bytes.Equal(afterFailure, corrupt) {
		t.Fatalf("corrupt original modified: %v", err)
	}
	if _, err := os.Stat(filepath.Join(avdDir, userdataCompactTmp)); !os.IsNotExist(err) {
		t.Fatal("scratch image left behind")
	}
}

// ==================== compact_budget_windows_test.go ====================
const compactFakeEnv = "MODAVD_TEST_COMPACT_BUDGET"

type compactFakeRequest struct {
	Allocated                             int64
	Missing, Corrupt, Snapshot, NoBacking bool
	CorruptOutput, Mismatch, LogArgs      bool
	Hold, Fail                            string
	DelayMillis                           int
	OutputSize                            int64
}

// Keep the controlled helper separate from TestMain and the #60 lifetime helper.
func init() {
	if req := os.Getenv(compactFakeEnv); req != "" && strings.EqualFold(filepath.Base(os.Args[0]), "qemu-img.exe") {
		os.Exit(compactFakeChild(req))
	}
}

func compactFakeChild(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 90
	}
	var req compactFakeRequest
	if json.Unmarshal(b, &req) != nil || len(os.Args) < 2 {
		return 91
	}
	stage := os.Args[1]
	f, err := os.OpenFile(path+".calls", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return 92
	}
	if req.LogArgs {
		fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
	} else {
		fmt.Fprintln(f, stage)
	}
	f.Close()
	if stage == req.Hold {
		os.WriteFile(path+".ready", []byte(stage), 0600)
		time.Sleep(30 * time.Second) // parent must cancel/timeout, never wait this out
	}
	if req.DelayMillis > 0 {
		time.Sleep(time.Duration(req.DelayMillis) * time.Millisecond)
	}
	if stage == req.Fail {
		return 7
	}
	switch stage {
	case "info":
		r := map[string]any{"backing-filename": "userdata-qemu.img", "backing-filename-format": "qcow2"}
		if req.Snapshot {
			r["snapshots"] = []any{map[string]any{"id": "1"}}
		}
		if req.NoBacking {
			delete(r, "backing-filename")
		}
		json.NewEncoder(os.Stdout).Encode(r)
	case "check":
		r := map[string]any{"check-errors": 0}
		if !req.Missing {
			r["allocated-clusters"] = req.Allocated
		}
		if req.Corrupt || (req.CorruptOutput && filepath.Base(os.Args[len(os.Args)-1]) == userdataCompactTmp) {
			r["corruptions"] = 1
		}
		json.NewEncoder(os.Stdout).Encode(r)
	case "convert":
		if err := compactTestImage(os.Args[len(os.Args)-1], req.OutputSize); err != nil {
			return 93
		}
	case "compare":
		if req.Mismatch {
			return 1
		}
	}
	return 0
}

func compactTestImage(path string, size int64) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	b := bytes.Repeat([]byte{0x6d}, 1<<20)
	// A 64 MiB virtual disk with 512-byte clusters. Only the controlled helper
	// reads these files; real-image tests use real qemu-img fixtures instead.
	binary.BigEndian.PutUint32(b[0:], 0x514649fb)
	binary.BigEndian.PutUint32(b[20:], 9)
	binary.BigEndian.PutUint64(b[24:], 64<<20)
	for remaining := size; remaining > 0; {
		n := min(remaining, int64(len(b)))
		if _, err = f.Write(b[:n]); err != nil {
			f.Close()
			return err
		}
		remaining -= n
	}
	return f.Close()
}

func compactFakeManager(t *testing.T, req compactFakeRequest) (*Manager, string, string) {
	t.Helper()
	m := New(managerTestRoot(t, 2), nil)
	copyTestExe(t, filepath.Join(m.Root.RuntimeSDK(), "emulator", "qemu-img.exe"))
	in, err := m.instance(2)
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(in.Dir, userdataOverlay)
	if err := compactTestImage(overlay, 32<<20); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.Root.Dir, "compact-request.json")
	b, _ := json.Marshal(req)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(compactFakeEnv, path)
	saved, savedFS := qemuScan, volumeFileSystem
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{} }
	// These tests are about the budget, not the volume: the real one is disk_integration_test's (ModAVD/ModAVD#142).
	volumeFileSystem = func(string) (string, error) { return "NTFS", nil }
	t.Cleanup(func() { qemuScan, volumeFileSystem = saved, savedFS })
	return m, path, overlay
}

func compactCalls(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path + ".calls")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Classic keeps its original five commands, backing format and scratch name.
func TestClassicCompactCommands(t *testing.T) {
	m, path, overlay := compactFakeManager(t, compactFakeRequest{LogArgs: true, OutputSize: 1 << 20})
	res, err := m.DiskCompact(t.Context(), 2)
	if err != nil || res == nil || res.Skipped || res.Overlay != overlay {
		t.Fatalf("compact: %+v %v", res, err)
	}
	tmp := filepath.Join(filepath.Dir(overlay), "userdata-qemu.cmp")
	want := strings.Join([]string{
		"info --output=json " + overlay,
		"check --output=json " + overlay,
		"convert -O qcow2 -B userdata-qemu.img -o backing_fmt=qcow2 " + overlay + " " + tmp,
		"check --output=json " + tmp,
		"compare " + overlay + " " + tmp,
		"",
	}, "\n")
	if got := compactCalls(t, path); got != want {
		t.Fatalf("classic commands: %q, want %q", got, want)
	}
}

func TestCompactBudgetThresholdPipeline(t *testing.T) {
	for _, delta := range []int64{-512, 0, 512} {
		t.Run(fmt.Sprint(delta), func(t *testing.T) {
			m, path, overlay := compactFakeManager(t, compactFakeRequest{Allocated: ((32 << 20) - (16 << 20) - delta) / 512, OutputSize: 1 << 20})
			before, _ := os.ReadFile(overlay)
			res, err := m.DiskCompact(context.Background(), 2)
			if err != nil {
				t.Fatal(err)
			}
			wantSkip := delta < 0
			if res.Skipped != wantSkip || *res.EstimatedReclaimableBytes != (16<<20)+delta {
				t.Fatalf("%+v", res)
			}
			calls := compactCalls(t, path)
			if strings.Contains(calls, "convert") == wantSkip || !strings.Contains(calls, "check") {
				t.Fatalf("stages: %s", calls)
			}
			if wantSkip {
				after, _ := os.ReadFile(overlay)
				if !bytes.Equal(before, after) || res.OnDiskDeltaBytes != 0 || res.BeforeOnDiskBytes != res.AfterOnDiskBytes {
					t.Fatal("skip changed original")
				}
			}
		})
	}
}

func TestCompactBudgetMissingAndGrowth(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			m, path, _ := compactFakeManager(t, compactFakeRequest{Missing: missing, OutputSize: 33 << 20})
			res, err := m.DiskCompact(context.Background(), 2)
			if err != nil {
				t.Fatal(err)
			}
			if res.Skipped || res.OnDiskDeltaBytes != 1<<20 || res.FreedBytes != 0 || res.AfterOnDiskBytes != 33<<20 {
				t.Fatalf("%+v", res)
			}
			if (res.EstimatedReclaimableBytes == nil) != missing || !strings.Contains(compactCalls(t, path), "compare") {
				t.Fatalf("%+v", res)
			}
		})
	}
}

func TestCompactBudgetValidationBeforeSkip(t *testing.T) {
	for _, req := range []compactFakeRequest{
		{Allocated: 64 << 20 / 512, Corrupt: true}, {Allocated: 64 << 20 / 512, Snapshot: true},
		{Allocated: 64 << 20 / 512, NoBacking: true}, {Allocated: 1 << 62}, {Fail: "check"},
	} {
		t.Run(fmt.Sprintf("%+v", req), func(t *testing.T) {
			m, path, overlay := compactFakeManager(t, req)
			before, _ := os.ReadFile(overlay)
			if res, err := m.DiskCompact(context.Background(), 2); err == nil || res != nil {
				t.Fatalf("accepted %+v %v", res, err)
			}
			after, _ := os.ReadFile(overlay)
			if !bytes.Equal(before, after) || strings.Contains(compactCalls(t, path), "convert") {
				t.Fatal("invalid input rewrote original")
			}
		})
	}
}

func TestCompactBudgetVerificationProtectsOriginal(t *testing.T) {
	for _, req := range []compactFakeRequest{
		{Fail: "convert"}, {Fail: "compare"}, {CorruptOutput: true}, {Mismatch: true},
	} {
		t.Run(fmt.Sprintf("%+v", req), func(t *testing.T) {
			req.OutputSize = 1 << 20
			m, _, overlay := compactFakeManager(t, req)
			before, err := os.ReadFile(overlay)
			if err != nil {
				t.Fatal(err)
			}
			if res, err := m.DiskCompact(context.Background(), 2); err == nil || res != nil {
				t.Fatalf("accepted %+v %v", res, err)
			}
			after, err := os.ReadFile(overlay)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("failed compact changed original: %v", err)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(overlay), userdataCompactTmp)); !os.IsNotExist(err) {
				t.Fatal("failed compact left scratch image")
			}
		})
	}
}

func compactAwaitStage(t *testing.T, path, stage string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(path + ".ready")
		if string(b) == stage {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("helper never entered %s", stage)
}

func TestCompactBudgetCancelProtectsOriginal(t *testing.T) {
	for _, stage := range []string{"convert", "compare"} {
		t.Run(stage, func(t *testing.T) {
			m, path, overlay := compactFakeManager(t, compactFakeRequest{Hold: stage, OutputSize: 1 << 20})
			before, _ := os.ReadFile(overlay)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := m.DiskCompact(ctx, 2); done <- err }()
			compactAwaitStage(t, path, stage)
			cancel()
			select {
			case err := <-done:
				if errs.CodeOf(err) != errs.Canceled {
					t.Fatalf("cancel: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancel did not stop helper")
			}
			after, _ := os.ReadFile(overlay)
			if !bytes.Equal(before, after) {
				t.Fatal("canceled compact changed original")
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(overlay), userdataCompactTmp)); !os.IsNotExist(err) {
				t.Fatal("canceled compact left scratch image")
			}
			// A retry must be able to take all the locks again.
			unlock, err := m.lockInstanceForCompact(2)
			if err != nil {
				t.Fatal(err)
			}
			unlock()
		})
	}
}

func TestCompactBudgetControlledTimeout(t *testing.T) {
	for _, stage := range []string{"convert", "compare"} {
		t.Run(stage, func(t *testing.T) {
			m, path, _ := compactFakeManager(t, compactFakeRequest{Hold: stage})
			start := time.Now()
			_, _, _, err := m.runQemuImg(context.Background(), 3*time.Second, stage, "unused")
			if errs.CodeOf(err) != errs.Timeout || time.Since(start) > 5*time.Second {
				t.Fatalf("timeout: %v", err)
			}
			if !strings.Contains(err.Error(), "3 秒内未完成") {
				t.Fatalf("timeout budget is unreadable: %v", err)
			}
			if b, _ := os.ReadFile(path + ".ready"); string(b) != stage {
				t.Fatal("timed out before helper started")
			}
		})
	}
	for _, budget := range []time.Duration{0, 15 * time.Second} {
		t.Run(budget.String(), func(t *testing.T) {
			m, _, _ := compactFakeManager(t, compactFakeRequest{DelayMillis: 250})
			if _, _, code, err := m.runQemuImg(context.Background(), budget, "compare", "unused"); err != nil || code != 0 {
				t.Fatalf("slow operation: code=%d %v", code, err)
			}
		})
	}
	t.Run("unbounded still cancels", func(t *testing.T) {
		m, path, _ := compactFakeManager(t, compactFakeRequest{Hold: "compare"})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { _, _, _, err := m.runQemuImg(ctx, 0, "compare", "unused"); done <- err }()
		compactAwaitStage(t, path, "compare")
		cancel()
		select {
		case err := <-done:
			if errs.CodeOf(err) != errs.Canceled {
				t.Fatalf("%v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("unknown-size operation ignored cancel")
		}
	})
}

// ==================== compact_compressed_windows_test.go ====================
func TestCompactRealCompressedSkip(t *testing.T) {
	sdk := os.Getenv("MODAVD_TEST_SDK_ROOT")
	if sdk == "" {
		t.Skip("requires existing qemu-img SDK")
	}
	qemuImg := filepath.Join(sdk, "emulator", "qemu-img.exe")
	m := New(managerTestRoot(t, 2), nil)
	// Root metadata, rather than a shared installation, selects the SDK.
	meta, _ := json.Marshal(map[string]any{"sdkRoot": sdk, "adbServerPort": 28391, "scriptAdbServerPort": 28392})
	if err := os.WriteFile(m.Root.MetadataPath(), meta, 0600); err != nil {
		t.Fatal(err)
	}
	in, err := m.instance(2)
	if err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(m.Root.Dir, "compressed-source.raw")
	data := bytes.Repeat([]byte{0x63}, 64<<20)
	if err := os.WriteFile(raw, data, 0600); err != nil {
		t.Fatal(err)
	}
	backing := filepath.Join(in.Dir, userdataBacking)
	overlay := filepath.Join(in.Dir, userdataOverlay)
	qemu := func(args ...string) {
		t.Helper()
		cmd := exec.Command(qemuImg, args...)
		cmd.Dir = in.Dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, b)
		}
	}
	qemu("create", "-f", "qcow2", backing, "64M")
	qemu("convert", "-c", "-O", "qcow2", "-B", userdataBacking, "-o", "backing_fmt=qcow2", raw, overlay)
	addCompactGarbage(t, overlay)
	before, err := os.ReadFile(overlay)
	if err != nil {
		t.Fatal(err)
	}
	id := compactFileID(t, overlay)
	res, err := m.DiskCompact(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Skipped || res.OnDiskDeltaBytes != 0 || res.FreedBytes != 0 || res.BeforeOnDiskBytes != res.AfterOnDiskBytes {
		t.Fatalf("compressed data must not be expanded for no estimated benefit: %+v", res)
	}
	if after, err := os.ReadFile(overlay); err != nil || !bytes.Equal(before, after) || id != compactFileID(t, overlay) {
		t.Fatalf("skip changed compressed image: %v", err)
	}
	qemu("compare", raw, overlay)
	qemu("check", overlay)
	t.Logf("real compressed skip: %+v", res)
}

// ==================== compact_next_windows_test.go ====================
// The shared SDK executable is a copy of the test binary (nextDiskManager).
// Leave allocation unknown to exercise convert even on a tiny fixture.
func nextCompactChild(fault string, args []string) int {
	out := json.NewEncoder(os.Stdout)
	path := args[len(args)-1]
	tmp := filepath.Base(path) == "userdata.cmp"
	switch args[0] {
	case "info":
		top := qemuImgInfoResult{Format: "qcow2", BackingFilename: "userdata.img", BackingFilenameFmt: "raw"}
		if hdr, err := readQcow2Header(path); err == nil {
			top.VirtualSize = hdr.VirtualSize
		}
		if !tmp {
			switch fault {
			case "noBacking":
				top.BackingFilename = ""
			case "noFormat":
				top.BackingFilenameFmt = ""
			case "wrongPath":
				top.BackingFilename = filepath.Join("other", "userdata.img")
			case "wrongFormat":
				top.BackingFilenameFmt = "qcow2"
			case "internal":
				top.Snapshots = []json.RawMessage{json.RawMessage("{}")}
			}
			out.Encode(top)
			return 0
		}
		raw := qemuImgInfoResult{Format: "raw"}
		switch fault {
		case "chainError":
			return 7
		case "badJSON":
			// A type error can still leave a complete-looking chain in the decoder.
			fmt.Print(`[{"format":"qcow2","backing-filename":"userdata.img","backing-filename-format":"raw","virtual-size":"bad"},{"format":"raw"}]`)
			return 0
		case "longChain":
			out.Encode([]qemuImgInfoResult{top, raw, raw})
			return 0
		case "shortChain":
			out.Encode([]qemuImgInfoResult{top})
			return 0
		case "absolute":
			top.BackingFilename = filepath.Join(filepath.Dir(path), "userdata.img")
		case "layer":
			top.Format = "raw"
		case "declared":
			top.BackingFilenameFmt = "qcow2"
		case "resolved":
			raw.Format = "qcow2"
		}
		out.Encode([]qemuImgInfoResult{top, raw})
	case "check":
		switch {
		case tmp && fault == "corrupt", !tmp && fault == "damaged":
			fmt.Print(`{"corruptions":1}`)
		case tmp && fault == "checkErrors", !tmp && fault == "sourceErrors":
			fmt.Print(`{"check-errors":1}`)
		case tmp && fault == "exit3", !tmp && fault == "exit2":
			fmt.Print(`{"check-errors":0}`)
			if tmp {
				return 3
			}
			return 2
		case fault == "skip", fault == "grow":
			fmt.Print(`{"allocated-clusters":1}`)
		default:
			fmt.Print(`{"check-errors":0}`)
		}
	case "convert":
		b, err := os.ReadFile(args[len(args)-2])
		if !tmp || err != nil || len(b) < 4096 || os.WriteFile(path, b[:4096], 0600) != nil {
			return 94
		}
		if fault == "convert" {
			return 7
		}
	case "resize":
		if len(args) != 5 || args[1] != "-f" || args[2] != "qcow2" || filepath.Base(args[3]) != "userdata.cmp" {
			return 95
		}
		if fault == "resize" {
			return 7
		}
		if fault == "unchanged" {
			return 0
		}
		virtual, err := strconv.ParseUint(args[4], 10, 64)
		if err != nil {
			return 96
		}
		b, err := os.ReadFile(args[3])
		if err != nil || len(b) < 32 {
			return 97
		}
		binary.BigEndian.PutUint64(b[24:], virtual)
		if os.WriteFile(args[3], b, 0600) != nil {
			return 98
		}
	case "compare":
		if fault == "different" {
			return 1
		}
		if fault == "compareError" {
			return 2
		}
	default:
		return 93
	}
	return 0
}

func TestNextCompact(t *testing.T) {
	const wrongBase = "整理后的副本是否使用了正确的基础磁盘"
	for _, tc := range []struct {
		name, want string
	}{
		{"success", ""}, {"skip", ""},
		{"running", "未关闭"}, {"busy", "正在启动"}, {"exfat", "NTFS"},
		{"hardlink", "个名称"}, {"symlink", "链接或重定向"},
		{"noBacking", "未引用基础磁盘"}, {"noFormat", "无法确定基础磁盘的格式"},
		{"missing", "正确的基础磁盘，不能整理"}, {"wrongPath", "正确的基础磁盘，不能整理"}, {"wrongFormat", "正确的基础磁盘，不能整理"},
		{"internal", "内部快照"}, {"memory", "内存快照"}, {"space", "请再腾出"},
		{"damaged", "先修复"}, {"sourceErrors", "先修复"}, {"exit2", "没有通过检查"},
		{"convert", "数据盘副本未能创建完成"}, {"corrupt", "放弃替换"}, {"checkErrors", "放弃替换"}, {"exit3", "副本未通过检查"},
		{"chainError", "无法检查数据盘副本"}, {"shortChain", wrongBase}, {"longChain", wrongBase}, {"badJSON", wrongBase}, {"absolute", wrongBase},
		{"layer", wrongBase}, {"declared", wrongBase}, {"resolved", wrongBase},
		{"different", "内容对不上"}, {"compareError", "无法核对原盘与副本的内容"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, i, log := nextDiskManager(t)
			dir := avd.Dir(m.Root, i)
			overlay := filepath.Join(dir, "userdata.img.qcow2")
			backing := filepath.Join(dir, "userdata.img")
			tmp := filepath.Join(dir, "userdata.cmp")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			read := func(path string) []byte {
				t.Helper()
				b, err := os.ReadFile(path)
				must(err)
				return b
			}
			req, err := json.Marshal(nextDiskFakeRequest{Log: log, CompactCase: tc.name})
			must(err)
			must(os.WriteFile(os.Getenv(nextDiskFakeEnv), req, 0600))
			if tc.name != "missing" {
				must(os.WriteFile(backing, []byte("raw disk"), 0600))
			}
			writeQcow2TestImage(t, overlay, 64<<30, 16)
			classic := filepath.Join(dir, userdataCompactTmp)
			must(os.WriteFile(classic, []byte("keep"), 0600))
			withVar(t, &volumeFileSystem, func(string) (string, error) {
				if tc.name == "exfat" {
					return "exFAT", nil
				}
				return "ReFS", nil
			})
			withVar(t, &hostDiskFree, func(path string) (uint64, error) {
				if path != dir {
					t.Fatal(path)
				}
				if tc.name == "space" {
					return 64 << 30, nil
				}
				return 500 << 30, nil
			})
			switch tc.name {
			case "busy":
				l, ok, err := win.TryLock(m.lockPath(i, "start"))
				if err != nil || !ok {
					t.Fatalf("lock: %v", err)
				}
				defer l.Unlock()
			case "running":
				qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{i: {PID: 4242}} }
			case "hardlink":
				must(os.Link(overlay, overlay+".alias"))
			case "symlink":
				must(os.Rename(overlay, overlay+".target"))
				err := os.Symlink(overlay+".target", overlay)
				if errors.Is(err, syscall.ERROR_PRIVILEGE_NOT_HELD) {
					t.Skip(err)
				}
				must(err)
			case "memory":
				must(os.MkdirAll(filepath.Join(dir, "snapshots", "saved"), 0700))
			}
			before := read(overlay)
			original, err := os.Lstat(overlay)
			must(err)
			res, err := m.DiskCompact(t.Context(), i)
			if tc.want != "" {
				if (tc.name == "running" || tc.name == "busy") && errs.CodeOf(err) != errs.Busy {
					t.Fatalf("want busy, got %v", err)
				}
				if err == nil || res != nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want %q, got %+v %v", tc.want, res, err)
				}
				if code := map[string]string{"exit2": "退出码 2", "exit3": "退出码 3"}[tc.name]; code != "" && !strings.Contains(errs.OutputOf(err), code) {
					t.Fatalf("missing diagnostic %q: %s", code, errs.OutputOf(err))
				}
				if cmd := map[string]string{"convert": "convert", "chainError": "info", "compareError": "compare"}[tc.name]; cmd != "" {
					if strings.Contains(err.Error(), "qemu-img") || !strings.Contains(errs.OutputOf(err), "qemu-img "+cmd) {
						t.Fatalf("compact: %v, output %q", err, errs.OutputOf(err))
					}
				}
			} else if err != nil || res == nil || res.Overlay != overlay || res.Skipped != (tc.name == "skip") {
				t.Fatalf("compact: %+v %v", res, err)
			}
			if tc.name == "success" {
				want := strings.Join([]string{
					"info --output=json " + overlay,
					"check --output=json " + overlay,
					"convert -O qcow2 -B userdata.img -o backing_fmt=raw " + overlay + " " + tmp,
					"check --output=json " + tmp,
					"info --backing-chain --output=json " + tmp,
					"compare " + overlay + " " + tmp,
				}, "\n")
				if got := strings.TrimSpace(string(read(log))); got != want || len(read(overlay)) != 4096 {
					t.Fatalf("unexpected rewrite: %s", got)
				}
			} else {
				current, err := os.Lstat(overlay)
				must(err)
				if !os.SameFile(original, current) || !bytes.Equal(before, read(overlay)) {
					t.Fatal("original changed")
				}
			}
			if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
				t.Fatalf("scratch left: %v", err)
			}
			if string(read(classic)) != "keep" || (tc.name != "missing" && string(read(backing)) != "raw disk") {
				t.Fatal("unrelated file changed")
			}
		})
	}
}

// ==================== compact_review_windows_test.go ====================
// The process verification script also runs this with syncFile growing the
// temporary file after flushing. That catches measuring before sync completes.
func TestCompactBudgetMeasuresAfterSync(t *testing.T) {
	m, _, overlay := compactFakeManager(t, compactFakeRequest{OutputSize: 33 << 20})
	res, err := m.DiskCompact(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := compactHostBytes(overlay)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped || res.AfterOnDiskBytes != actual || res.OnDiskDeltaBytes != actual-res.BeforeOnDiskBytes {
		t.Fatalf("reported allocation differs from flushed image: result=%+v actual=%d", res, actual)
	}
}

// ==================== compact_short_budget_test.go ====================
// verify_compact_process.py uses go's file overlay to shorten only the budget
// calculation to three seconds. The real DiskCompact timeout/cleanup path is
// unchanged, and normal tests never wait for the production multi-hour budget.
func TestCompactBudgetShortDeadline(t *testing.T) {
	if os.Getenv("MODAVD_TEST_COMPACT_SHORT_BUDGET") != "1" {
		t.Skip("run tests/verify/verify_compact_process.py to exercise scaled compact deadlines")
	}
	for _, stage := range []string{"convert", "compare"} {
		t.Run(stage, func(t *testing.T) {
			m, path, overlay := compactFakeManager(t, compactFakeRequest{Hold: stage, OutputSize: 1 << 20})
			before, err := os.ReadFile(overlay)
			if err != nil {
				t.Fatal(err)
			}
			if res, err := m.DiskCompact(context.Background(), 2); errs.CodeOf(err) != errs.Timeout || res != nil {
				t.Fatalf("expected compact timeout: %+v %v", res, err)
			}
			if b, _ := os.ReadFile(path + ".ready"); string(b) != stage {
				t.Fatal("helper never entered slow operation")
			}
			after, err := os.ReadFile(overlay)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("timeout changed original: %v", err)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(overlay), userdataCompactTmp)); !os.IsNotExist(err) {
				t.Fatal("timeout left scratch image")
			}
			unlock, err := m.lockInstanceForCompact(2)
			if err != nil {
				t.Fatal(err)
			}
			unlock()
		})
	}
}

// ==================== directchain_windows_test.go ====================
// The tests of setDirectChain and reportDirectChain as a whole. Windows only: the root with its fake adb server
// (portPlanRoot) is. What they decide is in the functions directchain_test.go tests on every host.

// A start's direct chaining against a guest answered in this process: setDirectChain, then reportDirectChain, as
// afterBoot runs them. probes are the outputs of directChainProbe in turn (out, exit code), every su script is
// recorded. It returns the scripts and the lines of the log about it, any level but debug.
func runDirectChain(t *testing.T, settings instsettings.Settings, probes [][2]string) (scripts, msgs []string) {
	t.Helper()
	r, _ := portPlanRoot(t)
	logs := &allLines{}
	m := New(r, logx.New(logs.sink))
	n := 0
	m.ADB.Exec = func(_ context.Context, args []string, stdout, _ io.Writer) int {
		cmd := args[len(args)-1]
		switch {
		case cmd == directChainProbe:
			if n >= len(probes) {
				t.Errorf("probe #%d: not expected", n+1)
				return 1
			}
			p := probes[n]
			n++
			fmt.Fprint(stdout, p[0])
			if p[1] != "" {
				return 1
			}
		case strings.HasPrefix(cmd, "su 0 "):
			scripts = append(scripts, cmd)
		}
		return 0
	}
	inst := &avd.Instance{Index: 2, Name: "mas_2", Config: avd.NewIni()}
	before := m.setDirectChain(context.Background(), inst, settings)
	m.reportDirectChain(context.Background(), inst, settings, before)
	if n != len(probes) {
		t.Errorf("%d probes, want %d", n, len(probes))
	}
	for _, l := range logs.lines {
		if strings.Contains(l, "转译层直接链接") { // not the debug lines
			msgs = append(msgs, l)
		}
	}
	return scripts, msgs
}

const chainBridge = "[ro.dalvik.vm.native.bridge]: [libmodavd_bridge.so]\n"

const chainDefault = "com.hypergryph.arknights,com.hypergryph.arknights.bilibili"

// directChainOff is the settings of MODAVD_NDK_DIRECT_CHAIN=0: the list set empty.
func directChainOff(t *testing.T) instsettings.Settings {
	t.Helper()
	settings, warns := instsettings.Load(t.TempDir(), func(k string) string {
		if k == instsettings.NDKDirectChainEnv {
			return "0"
		}
		return ""
	})
	if len(warns) != 0 || settings.NDKDirectChain != nil {
		t.Fatalf("settings %q %q", settings.NDKDirectChain, warns)
	}
	return settings
}

// The default list on a fresh boot: stage, target, the zygote marker, then the master switch, in one root script; the
// zygote restarted afterwards (a new pid), so the log says written, without a "next boot".
func TestDirectChainDefault(t *testing.T) {
	scripts, msgs := runDirectChain(t, instsettings.Defaults(), [][2]string{
		{chainBridge + "zygote64_pid=812\n", ""},
		{chainBridge + "[modavd.chain]: [1]\n[modavd.chain.stage]: [3]\n[modavd.chain.target]: [" + chainDefault + "]\n" +
			"[modavd.mgr.chain.zygote]: [812]\nzygote64_pid=1544\n", ""},
	})
	want := "su 0 sh -c 'setprop modavd.chain.stage 3; setprop modavd.chain.target " + chainDefault +
		"; setprop modavd.mgr.chain.zygote 812; setprop modavd.chain 1'"
	if !reflect.DeepEqual(scripts, []string{want}) {
		t.Errorf("scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "名单已写进客体属性: com.hypergryph.arknights、com.hypergryph.arknights.bilibili") ||
		strings.Contains(msgs[0], "下次开机") {
		t.Errorf("log %q", msgs)
	}
}

// Set before (earlyGuestFixes) and the same zygote still runs: nothing to write, and the log says the next boot.
func TestDirectChainZygoteNotRestarted(t *testing.T) {
	set := chainBridge + "[modavd.chain]: [1]\n[modavd.chain.stage]: [3]\n[modavd.chain.target]: [" + chainDefault + "]\n" +
		"[modavd.mgr.chain.zygote]: [812]\nzygote64_pid=812\n"
	scripts, msgs := runDirectChain(t, instsettings.Defaults(), [][2]string{{set, ""}, {set, ""}})
	if len(scripts) != 0 {
		t.Errorf("scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "下次开机才生效") {
		t.Errorf("log %q", msgs)
	}
}

// An empty list on a boot that has nothing set: not one modavd.chain* property is written, and nothing is logged.
func TestDirectChainEmptyListSetsNothing(t *testing.T) {
	fresh := chainBridge + "zygote64_pid=812\n"
	scripts, msgs := runDirectChain(t, directChainOff(t), [][2]string{{fresh, ""}, {fresh, ""}})
	if len(scripts) != 0 || len(msgs) != 0 {
		t.Errorf("scripts %q, log %q", scripts, msgs)
	}
}

// An empty list turns the switch off; a failed read-back is not confirmed, least of all as cleared.
func TestDirectChainCleared(t *testing.T) {
	on := chainBridge + "[modavd.chain]: [1]\n[modavd.chain.target]: [com.hypergryph.arknights]\nzygote64_pid=9\n"
	scripts, msgs := runDirectChain(t, directChainOff(t), [][2]string{
		{on, ""},
		{chainBridge + "[modavd.chain]: [0]\n[modavd.chain.target]: [com.hypergryph.arknights]\nzygote64_pid=9\n", ""},
	})
	if !reflect.DeepEqual(scripts, []string{"su 0 sh -c 'setprop modavd.chain 0'"}) {
		t.Errorf("scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "名单已清空") {
		t.Errorf("log %q", msgs)
	}
	_, msgs = runDirectChain(t, instsettings.Defaults(), [][2]string{{"", "fails"}, {"", "fails"}})
	if len(msgs) != 1 || !strings.Contains(msgs[0], "读不回客体属性，没确认") {
		t.Errorf("log %q", msgs)
	}
	// the list set empty and a guest that cannot be read: what an earlier start of this boot set may still be on
	scripts, msgs = runDirectChain(t, directChainOff(t), [][2]string{{"", "fails"}, {"", "fails"}})
	if len(scripts) != 0 || len(msgs) != 1 || !strings.Contains(msgs[0], "名单设成了空，但读不了客体属性，没确认") {
		t.Errorf("scripts %q, log %q", scripts, msgs)
	}
}

// The list set empty, the first read fails (nothing written) and the read-back finds the switch an earlier start of
// this boot set still on: it is turned off there and confirmed, not only warned about.
func TestDirectChainClearedAfterFailedRead(t *testing.T) {
	on := chainBridge + "[modavd.chain]: [1]\n[modavd.chain.target]: [com.hypergryph.arknights]\nzygote64_pid=9\n"
	off := chainBridge + "[modavd.chain]: [0]\n[modavd.chain.target]: [com.hypergryph.arknights]\nzygote64_pid=9\n"
	scripts, msgs := runDirectChain(t, directChainOff(t), [][2]string{{"", "fails"}, {on, ""}, {off, ""}})
	if !reflect.DeepEqual(scripts, []string{"su 0 sh -c 'setprop modavd.chain 0'"}) {
		t.Errorf("scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "名单已清空") {
		t.Errorf("log %q", msgs)
	}
	// the switch stays on after that: the warning, not "cleared"
	scripts, msgs = runDirectChain(t, directChainOff(t), [][2]string{{"", "fails"}, {on, ""}, {on, ""}})
	if len(scripts) != 1 || len(msgs) != 1 || !strings.Contains(msgs[0], "没关上") {
		t.Errorf("scripts %q, log %q", scripts, msgs)
	}
}

// ==================== next_create_adb_windows_test.go ====================
const createProbeBoot = "1\r\n12345678-1234-1234-1234-123456789abc\r\nusb="

func TestNextCreatePrivateADB(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	q, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok || !q.Alive() {
		t.Fatal("cannot pin test process")
	}
	withVar(t, &bootPollInterval, time.Millisecond)
	const i = 3
	serial := r.Ports().Serial(i)
	want := []string{"-P", strconv.Itoa(r.AdbServerPort()), "-s", serial, "shell", emuboot.USBProbe}
	registers := 0
	withVar(t, &registerBooted, func(_ context.Context, got *Manager, index int) bool {
		if got != m || index != i {
			t.Fatal("registered another instance")
		}
		registers++
		return true
	})
	for _, tc := range []struct {
		name    string
		replies []string
		code    string
		budget  time.Duration
	}{
		{"boot then disconnect", []string{"mtp/mtp", "offline", "missing", "adb/adb"}, "", time.Minute},
		{"stable", []string{"adb/adb"}, "", time.Minute},
		{"new boot", []string{"mtp/mtp", "reboot"}, errs.LaunchFailed, time.Minute},
		{"canceled", []string{"cancel"}, errs.Canceled, time.Minute},
		{"helper error preserves same-boot identity", []string{"mtp/mtp", "helper error", "reboot"}, errs.LaunchFailed, time.Minute},
		{"one probe at zero budget", []string{"adb/adb"}, "", 0},
		{"one probe at negative budget", []string{"adb/adb"}, "", -time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			count := 0
			m.ADB.Exec = func(_ context.Context, args []string, out, stderr io.Writer) int {
				if !slices.Equal(args, want) || count >= len(tc.replies) {
					t.Fatalf("unexpected operation %q after %d replies", args, count)
				}
				reply := tc.replies[count]
				count++
				switch reply {
				case "offline":
					fmt.Fprintln(stderr, "error: device offline")
					return 1
				case "missing":
					fmt.Fprintf(stderr, "error: device '%s' not found", serial)
					return 1
				case "reboot":
					fmt.Fprint(out, strings.Replace(createProbeBoot, "12345678", "87654321", 1)+"adb/adb")
				case "helper error":
					fmt.Fprintln(stderr, "getprop failed")
					return 1
				case "cancel":
					cancel()
					fmt.Fprint(out, createProbeBoot+"adb/adb")
				default:
					fmt.Fprint(out, createProbeBoot+reply)
				}
				return 0
			}
			beats := 0
			err := m.waitNextCreateADB(ctx, i, q, tc.budget, func(p host.Process) {
				if p.PID != q.PID || p.Created != q.Created {
					t.Fatal("heartbeat named a different process")
				}
				beats++
			})
			if (err == nil) != (tc.code == "") || (err != nil && errs.CodeOf(err) != tc.code) ||
				count != len(tc.replies) || beats != count {
				t.Fatalf("got err=%v after %d probes (%d heartbeats)", err, count, beats)
			}
		})
	}
	if registers != 1 {
		t.Fatalf("register attempts = %d", registers)
	}
	q.Created++ // The same PID no longer identifies the process we launched.
	if err := m.waitNextCreateADB(t.Context(), i, q, time.Second, nil); errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("unrequested exit: %v", err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0700); err != nil {
		t.Fatal(err)
	}
	if !m.recordStoppedQemu(i, q) {
		t.Fatal("could not write a stop record")
	}
	if err := m.waitNextCreateADB(t.Context(), i, q, time.Second, nil); !errors.Is(err, errBootStopped) {
		t.Fatalf("requested stop: %v", err)
	}
	q.Created++
	if err := m.waitNextCreateADB(t.Context(), i, q, time.Second, nil); errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("stop for a different process: %v", err)
	}
}

// The probe's timeout is only a warning; an image need not actually use USB
// ADB. A canceled create is different even if its USB wait ends at once.
func TestNextCreateADBTimeout(t *testing.T) {
	r, _ := portPlanRoot(t)
	q, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok || !q.Alive() {
		t.Fatal("cannot pin test process")
	}
	// Shorten the same cap the production wait uses; no real guests or USB.
	withVar(t, &adbAfterBootWait, 500*time.Millisecond)
	for _, tc := range []struct {
		name, reply string
		canceled    bool
	}{
		{"persistent MTP", createProbeBoot + "mtp/mtp", false},
		{"properties disagree", createProbeBoot + "adb/mtp", false},
		{"probe command error", "getprop failed", false},
		{"parent canceled", createProbeBoot + "mtp/mtp", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			warns := 0
			m := New(r, logx.New(func(level logx.Level, msg string) {
				if level == logx.Warn && strings.Contains(msg, "继续正常初始化") {
					warns++
				}
			}))
			probes := 0
			m.ADB.Exec = func(_ context.Context, _ []string, out, stderr io.Writer) int {
				probes++
				if tc.canceled {
					cancel()
				}
				if tc.reply == "getprop failed" {
					fmt.Fprint(stderr, tc.reply)
					return 1
				}
				fmt.Fprint(out, tc.reply)
				return 0
			}
			err := m.waitNextCreateADB(ctx, 3, q, time.Minute, nil)
			if tc.canceled {
				if errs.CodeOf(err) != errs.Canceled || warns != 0 {
					t.Fatalf("canceled err=%v warnings=%d", err, warns)
				}
			} else if err != nil || warns != 1 {
				t.Fatalf("timeout err=%v warnings=%d", err, warns)
			}
			if probes == 0 {
				t.Fatal("no probe attempted")
			}
		})
	}
}

// ==================== next_services_windows_test.go ====================
// No emulator or real adb. Use an existing Play fixture with an intact
// installed module and no eligible optional libraries.
func TestE25ModuleLifecycle(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{})
	off := noServices(t)
	on, err := (nextServices{clean: true}).payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	live := off
	var pending *nextServicePayload
	var writes, receipts int
	f := &nextBootFake{}
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(cmd, nextProbe):
			orig, fix := guestpatch.SHA256Hex([]byte("stock")), guestpatch.SHA256Hex([]byte(fakeAliasData))
			write := func(p nextServicePayload) {
				fmt.Fprintf(out, "original=%s\nalias=%s\nversionCode=%d\n%s  linker64.alias\n%s  %s\n", orig, fix, nextModuleVersion, fix, nextSEPolicySHA256, nextSEPolicyFile)
				for name, sum := range p.sums {
					fmt.Fprintf(out, "%s  %s\n", sum, name)
				}
			}
			fmt.Fprintln(out, "installed")
			write(live)
			if pending != nil {
				fmt.Fprintln(out, nextPendingMarker)
				write(*pending)
			}
		case strings.Contains(cmd, "ksud module install"):
			writes++
			fmt.Fprintln(out, "MODAVD_MODULE_INSTALLED")
		case strings.Contains(cmd, "service-$1.ready"):
			receipts++
			fmt.Fprintln(out, "cleanup=ready")
		case strings.Contains(cmd, "modavd-proxyd start") || strings.Contains(cmd, " daemon off"):
			t.Errorf("started a guest daemon via adb: %s", cmd)
		default:
			return f.exec(ctx, args, out, stderr)
		}
		return 0
	}
	run := func(mode bootSetup, restart bool, n int) {
		t.Helper()
		got, err := m.ensureNextKernelSU(t.Context(), inst, mode, &progressor{}, true, true)
		// Finishing module installation is not itself a receipt check. A
		// normal launch carries the expected services to the final boot step.
		if !restart && got.services.Cleanup {
			if err := got.services.verify(m.linkerIO(t.Context(), inst).guestIO, func() { t.Error("unexpected cleanup failure") }); err != nil {
				t.Fatal(err)
			}
		}
		if err != nil || got.restart != restart || writes != n {
			t.Fatalf("boot=%+v writes=%d error=%v", got, writes, err)
		}
	}
	run(setupLaunched, false, 0)
	keep := func(value bool) {
		if err := m.Root.UpdateInstanceMeta(inst.Index, map[string]*jsonord.Value{appKeepaliveKey: jsonord.NewBool(value)}); err != nil {
			t.Fatal(err)
		}
	}
	keep(false)
	run(setupAdopted, false, 1)
	pending = &on
	run(setupAdopted, false, 1)
	run(setupLaunched, true, 1)
	live, pending = on, nil
	run(setupLaunched, false, 1)
	if receipts != 1 {
		t.Fatalf("missing live receipt: %d", receipts)
	}
	keep(true)
	run(setupLaunched, true, 2)
	live = off
	run(setupLaunched, false, 2)
}

func TestE25NextProxySave(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{})
	m.ADB.Exec = func(context.Context, []string, io.Writer, io.Writer) int {
		t.Error("Next proxy setting must not touch the running guest")
		return 1
	}
	off := false
	got, err := m.SetAppProxy(t.Context(), inst.Index, appproxy.Change{Enabled: &off})
	if err != nil || got.Applied != "next_boot" || got.Enabled {
		t.Fatalf("saved=%+v error=%v", got, err)
	}
}

func TestE25R2MalformedProxyStillBoots(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	warns := 0
	m := New(r, logx.New(func(level logx.Level, msg string) {
		if level == logx.Warn && strings.Contains(msg, "按应用代理设置格式有误") {
			warns++
		}
	}))
	in := nextBootInstance(t, m, CreateRequest{})
	if err := m.Root.UpdateInstanceMeta(in.Index, map[string]*jsonord.Value{
		appproxy.MetaKey: jsonord.NewString("not an object"), appKeepaliveKey: jsonord.NewBool(false),
	}); err != nil {
		t.Fatal(err)
	}
	p, err := m.readNextServices(in.Index)
	if err != nil || !p.clean || len(p.proxy) != 0 || warns != 1 {
		t.Fatalf("profile=%+v err=%v warnings=%d", p, err, warns)
	}
}

func TestE25R2DiagnosticsHiddenOnRootlessBoot(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	if err := m.Root.UpdateInstanceMeta(in.Index, map[string]*jsonord.Value{"diagnostics": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	v := m.instanceInfo(t.Context(), in, nil, nil)
	if !v.Diagnostics || !v.EngineCaps.Diagnostics {
		t.Fatal("rooted diagnostics not shown")
	}
	writeTestFile(t, instsettings.Path(in.Dir), "[guest]\nnext_kernelsu = \"off\"\n")
	v = m.instanceInfo(t.Context(), in, nil, nil)
	if v.Diagnostics || v.EngineCaps.Diagnostics || !v.EngineCaps.AppKeepalive {
		t.Fatalf("rootless diagnostics shown: %+v", v.EngineCaps)
	}
}

func TestE25R2ReceiptAtEndOfSetup(t *testing.T) {
	for _, proxy := range []bool{false, true} {
		t.Run(fmt.Sprint("proxy=", proxy), func(t *testing.T) {
			noQemuProcesses(t)
			fakeNextQemu(t)
			fastDebloatWait(t)
			r, _ := portPlanRoot(t)
			warnings := 0
			m := New(r, logx.New(func(level logx.Level, msg string) {
				if level == logx.Warn && strings.Contains(msg, "后台应用清理未就绪") {
					warnings++
				}
			}))
			in := nextBootInstance(t, m, CreateRequest{})
			writeMinimalAPK(t, r.ImeAPK(), hostImePackage, nextHostImeMinVersion)
			setting := appproxy.Setting{Enabled: proxy, Server: "http://10.0.2.2:8899", Apps: []string{"org.example.test"}}
			if err := m.Root.UpdateInstanceMeta(in.Index, map[string]*jsonord.Value{
				appKeepaliveKey: jsonord.NewBool(false), appproxy.MetaKey: settingValue(nil, setting),
			}); err != nil {
				t.Fatal(err)
			}
			load := func(string) ([]byte, error) { return []byte("mock daemon"), nil }
			old := nextDaemonBytes
			nextDaemonBytes = load
			t.Cleanup(func() { nextDaemonBytes = old })
			p, err := m.readNextServices(in.Index)
			if err != nil {
				t.Fatal(err)
			}
			payload, err := p.payload("x86_64", load)
			if err != nil {
				t.Fatal(err)
			}
			f := &nextBootFake{}
			var checked bool
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				cmd := strings.Join(args, " ")
				switch {
				case strings.HasSuffix(cmd, nextProbe):
					fmt.Fprintf(out, "installed\noriginal=%s\nalias=%s\nversionCode=%d\n%s  linker64.alias\n%s  %s\n",
						guestpatch.SHA256Hex([]byte("stock")), guestpatch.SHA256Hex([]byte(fakeAliasData)), nextModuleVersion, guestpatch.SHA256Hex([]byte(fakeAliasData)), nextSEPolicySHA256, nextSEPolicyFile)
					for name, sum := range payload.sums {
						fmt.Fprintf(out, "%s  %s\n", sum, name)
					}
					return 0
				case strings.Contains(cmd, "service-$1.ready"):
					checked = true
					if f.countExact(hostImeProbeScript) == 0 {
						t.Error("asked for receipts before the host IME step")
					}
					fmt.Fprintln(out, "proxy=missing\ncleanup=missing")
					return 0
				default:
					return f.exec(ctx, args, out, stderr)
				}
			}
			_, err = m.afterBoot(t.Context(), in, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", &progressor{})
			if !checked || warnings != 1 || (proxy && errs.CodeOf(err) != errs.NotReady) || (!proxy && err != nil) {
				t.Fatalf("checked=%v warnings=%d error=%v", checked, warnings, err)
			}
		})
	}
}

// Full Start flow, with the test process and in-memory adb fixtures instead
// of an emulator. This is the same QEMU that a failed start leaves running.
func TestE25R3SameBootStartRetriesRequiredProxyReceipt(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	if err := writeInitMetaFixture(m.Root, in.Index, true, "pixel", "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	m.guestTune().RecordPreinstalledVersion(in.Index)
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), in.Index, r.Ports().Console(in.Index), false, "")
	writeNextRuntime(t, adb.NextDiscoveryDir(r), q.PID, fmt.Sprintf(nextRuntimeIni, r.Ports().Adb(in.Index), r.Ports().Console(in.Index), in.Dir, r.Ports().Console(in.Index)+2), time.Now())
	withVar(t, &startFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &waitBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &listQemuProcesses, func() ([]host.Process, error) { return []host.Process{q}, nil })
	withVar(t, &afterBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) { return true, true })
	bootID := testBootA
	failRead := false
	withVar(t, &guestBootRead, func(_ int, reregister bool) (bool, string, bool) {
		if failRead && reregister {
			failRead = false
			return false, "", false
		}
		return true, bootID, false
	})
	f := &nextBootFake{}
	queries := 0
	var receiptBoot string
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		if strings.Contains(cmd, "service-$1.ready") {
			queries++
			if !strings.Contains(cmd, `[ "$boot" = "`+bootID+`" ] || exit 1`) {
				t.Errorf("receipt not pinned to current boot %s", bootID)
			}
			if receiptBoot == bootID {
				fmt.Fprintln(out, "proxy=ready\ncleanup=missing")
			} else {
				fmt.Fprintln(out, "proxy=missing\ncleanup=missing")
			}
			return 0
		}
		return f.exec(ctx, args, out, stderr)
	}
	withVar(t, &startPrepareLaunch, func(*Manager, context.Context, *avd.Instance, instsettings.Settings, bool, ...string) (*launchPlan, error) {
		t.Error("adopting Start must not launch again")
		return nil, errs.New(errs.Internal, "unexpected launch")
	})
	// A temporary write failure on adoption must not eat the only copy
	// of the launch intent, even when ordinary setup has already expired.
	if err := m.writeSetupMarker(in.Index, setupMarker{QemuPID: q.PID, QemuCreated: q.Created,
		ValidUntil: time.Now().Add(-time.Hour).Unix(), NextServices: &emuboot.ServiceExpectation{Proxy: true}}); err != nil {
		t.Fatal(err)
	}
	blocked := m.nextServiceBootPath(in.Index)
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(t.Context(), in.Index, StartOptions{NoBridge: true, Timeout: time.Second * 15}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("adopted without persisting the requirement: %v", err)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if mk, ok := m.readSetupMarker(in.Index); !ok || !mk.Matches(q) || mk.NextServices == nil || !mk.NextServices.Proxy {
		t.Fatal("lost the only proxy intent on write failure")
	}
	// The original launch wanted a proxy, but the settings for the next
	// cold boot now say off. Re-reading metadata would silently drop the check.
	if err := m.writeSetupMarker(in.Index, setupMarker{QemuPID: q.PID, QemuCreated: q.Created,
		ValidUntil: time.Now().Add(time.Hour).Unix(), NextServices: &emuboot.ServiceExpectation{Proxy: true}}); err != nil {
		t.Fatal(err)
	}
	start := func(wantFail bool) {
		t.Helper()
		done := false
		res, err := m.Start(t.Context(), in.Index, StartOptions{NoBridge: true, Timeout: time.Second * 15, Progress: func(p Progress) {
			if p.Step == "done" {
				done = true
			}
		}})
		rec, recordErr := m.readNextServiceBoot(in.Index)
		if recordErr != nil || !rec.names(q) || !rec.Expect.Proxy || rec.BootID != bootID || rec.Verified == wantFail {
			t.Fatalf("boot record=%+v error=%v", rec, recordErr)
		}
		if wantFail {
			if errs.CodeOf(err) != errs.NotReady || done || res != nil || !m.nextBootProxyPending(in.Index, q, func() string { return bootID }) {
				t.Fatalf("reported ready without a matching proxy receipt: res=%+v err=%v done=%t", res, err, done)
			}
			if rr, ok := m.readiness().Read(in.Index); ok && rr.Done && rr.BootID == bootID {
				t.Fatal("marked failed boot ready")
			}
		} else if err != nil || !done || res == nil || res.Launched || m.nextBootProxyPending(in.Index, q, func() string { return bootID }) {
			t.Fatalf("valid receipt did not finish in-place: res=%+v err=%v done=%t", res, err, done)
		}
	}
	start(true)
	start(true)
	m.removeSetupMarker(in.Index) // ordinary adoption after expiry still cannot skip the saved requirement
	start(true)
	receiptBoot = testBootA
	failRead = true
	start(false)
	if failRead {
		t.Fatal("boot ID failure not injected")
	}
	bootID = testBootB // guest reboot inside the same QEMU; the old receipt must fail
	start(true)
	receiptBoot = testBootB
	start(false)
	receiptBoot = ""
	if _, err := m.Start(t.Context(), in.Index, StartOptions{NoBridge: true, Timeout: time.Second * 15}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("missing receipt on same-boot recheck: %v", err)
	}
	if r, err := m.readNextServiceBoot(in.Index); err != nil || r.Verified {
		t.Fatalf("failed recheck left the old success: %+v %v", r, err)
	}
	if queries != 7 {
		t.Fatalf("checked %d times, want seven", queries)
	}
}

func TestE25R3NewQEMUUsesItsOwnReceiptRequirements(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	i := in.Index
	old := host.Process{PID: 45, Created: 123}
	fresh := host.Process{PID: 45, Created: 456}
	if _, err := m.trackNextServiceBoot(i, old, testBootA, &nextServiceExpect{Proxy: true}); err != nil {
		t.Fatal(err)
	}
	if r, err := m.trackNextServiceBoot(i, fresh, testBootB, nil); r != nil || err != nil {
		t.Fatalf("plain adoption inherited another process's requirements: %+v %v", r, err)
	}
	if m.nextBootProxyPending(i, fresh, func() string { return testBootB }) {
		t.Fatal("reused PID held another boot")
	}
	tracked, err := m.trackNextServiceBoot(i, fresh, testBootB, &nextServiceExpect{Cleanup: true})
	if err != nil || tracked == nil || tracked.BootID != testBootB || tracked.Expect.Proxy || !tracked.Expect.Cleanup {
		t.Fatalf("new boot got stale requirements: %+v %v", tracked, err)
	}
}

func TestNextProxyStatusRequiresReceiptForCurrentGuest(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	var warnings logx.Collector
	m := New(r, logx.New(warnings.Sink()))
	in := nextBootInstance(t, m, CreateRequest{})
	i := in.Index
	q := host.Process{PID: 45, Created: 123}
	withVar(t, &statusBooted, func(*Manager, context.Context, int) (bool, bool) { return true, true })
	reads := 0
	id := testBootA
	withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) {
		reads++
		return true, id, false
	})
	m.ADB.Exec = (&nextBootFake{}).exec
	check := func(want string, probes int) {
		t.Helper()
		reads = 0
		got := m.instanceInfo(t.Context(), in, &q, nil)
		if !got.Booted || string(got.Status) != want || reads != probes {
			t.Fatalf("status=%s booted=%t boot reads=%d; want %s and %d reads", got.Status, got.Booted, reads, want, probes)
		}
	}
	path := m.nextServiceBootPath(i)
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if rec, err := m.trackNextServiceBoot(i, q, testBootA, nil); rec != nil || err != nil || len(warnings.Messages()) == 0 {
		t.Fatalf("corrupt record should only warn on plain adoption: %+v %v %v", rec, err, warnings.Messages())
	}
	check(string(StatusOnline), 0)
	// Expired tuning and no start lock: a failed first write has not
	// transferred this boot's proxy requirement out of the marker yet.
	mk := setupMarker{QemuPID: q.PID, QemuCreated: q.Created, ValidUntil: time.Now().Add(-time.Hour).Unix(),
		NextServices: &emuboot.ServiceExpectation{Proxy: true}}
	if err := m.writeSetupMarker(i, mk); err != nil {
		t.Fatal(err)
	}
	check(string(StatusStarting), 0)
	q.Created++
	check(string(StatusOnline), 0)
	q.Created--
	rec, err := m.trackNextServiceBoot(i, q, testBootA, (*nextServiceExpect)(mk.NextServices))
	if err != nil || rec == nil || !rec.Expect.Proxy {
		t.Fatalf("lost launch intent: %+v %v", rec, err)
	}
	check(string(StatusStarting), 0)
	rec.Verified = true
	if err := m.writeNextServiceBoot(i, *rec); err != nil {
		t.Fatal(err)
	}
	m.removeSetupMarker(i)
	check(string(StatusOnline), 1)
	id = testBootB
	check(string(StatusStarting), 1)
	id = ""
	check(string(StatusStarting), 1)
	id = testBootA
	// A Start canceled before receipt verification cannot undo the prior
	// acknowledgement for the same process and kernel.
	if _, err := m.trackNextServiceBoot(i, q, id, nil); err != nil {
		t.Fatal(err)
	}
	check(string(StatusOnline), 1)
}

// ==================== nextdebloat_windows_test.go ====================
func TestAfterBootNextDebloatNetworkGap(t *testing.T) {
	const list = "pm list packages --user 0"
	for _, tc := range []struct {
		name              string
		network, wantWait time.Duration
		wantReads         int
	}{
		{"short setup", time.Second, time.Second, 2},
		{"interval covered", 3 * time.Second, 0, 2},
		{"expired during setup", time.Minute, 2 * time.Second, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			fakeNextQemu(t)
			f := &nextBootFake{packages: []string{"com.google.android.youtube"}}
			synctest.Test(t, func(t *testing.T) {
				var reads []time.Time
				var wifiDone time.Time
				m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
					cmd := args[len(args)-1]
					switch {
					case cmd == list:
						if ctx.Err() != nil {
							t.Fatalf("package list: %v", ctx.Err())
						}
						reads = append(reads, time.Now())
					case strings.Contains(cmd, "cmd wifi list-networks"):
						if len(reads) != 1 {
							t.Errorf("reads before Wi-Fi = %d", len(reads))
						}
						time.Sleep(tc.network)
						wifiDone = time.Now()
					case strings.Contains(cmd, "pm disable-user"):
						if len(reads) != tc.wantReads || f.count("svc bluetooth disable") != 1 {
							t.Error("changed packages before Bluetooth or list verification")
						}
					}
					return f.exec(ctx, args, out, stderr)
				}
				if _, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupLaunched,
					avd.OrientationLandscape, time.Time{}, "", "", &progressor{}); err != nil {
					t.Fatal(err)
				}
				if len(reads) != tc.wantReads || wifiDone.IsZero() || f.count("pm disable-user") != 1 {
					t.Fatalf("reads=%v wifiDone=%v disables=%d", reads, wifiDone, f.count("pm disable-user"))
				}
				last := reads[len(reads)-1]
				if got := last.Sub(wifiDone); got != tc.wantWait || last.Sub(reads[len(reads)-2]) < nextPreinstalledPolicy.ListInterval {
					t.Fatalf("reads=%v wait=%v want=%v", reads, got, tc.wantWait)
				}
			})
		})
	}
}

// A stalled pm must see the step's deadline, including on the last list read.
// The boot context must still work when the step returns.
func TestAfterBootNextDebloatTimeout(t *testing.T) {
	const (
		list     = "pm list packages --user 0"
		disabled = "pm list packages -d --user 0"
		youtube  = "com.google.android.youtube"
		gmail    = "com.google.android.gm"
		already  = "com.google.android.apps.bard"
		batch    = "pm disable-user --user 0 " + youtube + " ; pm disable-user --user 0 " + gmail
		budget   = 250 * time.Millisecond
	)
	for _, tc := range []struct {
		name        string
		block       string
		blockAt     int
		catchUp     bool
		wantDisable int
		wantChecks  int
	}{
		{"second list read", list, 2, false, 0, 0},
		{"first disable", batch, 1, false, 1, 1},
		{"verification", disabled, 2, false, 1, 2},
		{"catch-up", batch, 1, true, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var warnings logx.Collector
			var deadline, afterDebloat time.Time
			m := New(r, logx.New(warnings.Sink(), func(_ logx.Level, msg string) {
				if tc.catchUp && strings.Contains(msg, "补做没做完") {
					afterDebloat = time.Now()
				}
			}))
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			if tc.catchUp {
				if err := m.Root.UpdateInstanceMeta(inst.Index, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
					t.Fatal(err)
				}
			}
			fakeNextQemu(t)
			fastDebloatWait(t)
			saved := nextPreinstalledPolicy.Timeout
			t.Cleanup(func() { nextPreinstalledPolicy.Timeout = saved })
			nextPreinstalledPolicy.Timeout, nextPreinstalledPolicy.ListTimeout = budget, 2*time.Second
			if tc.block == list {
				nextPreinstalledPolicy.Timeout, nextPreinstalledPolicy.ListTimeout = 2*time.Second, budget
			}
			f := &nextBootFake{packages: []string{youtube, gmail, already}, disabled: []string{already}}
			blocked := false
			// Keep fixture startup on the real clock, but isolate the simulated boot deadline from host scheduling.
			synctest.Test(t, func(t *testing.T) {
				m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
					cmd := args[len(args)-1]
					if cmd == list && f.listCalls == 0 {
						deadline, _ = ctx.Deadline()
					}
					if cmd == tc.block && f.countExact(cmd)+1 == tc.blockAt {
						blocked = true
						f.cmds = append(f.cmds, cmd)
						if d, ok := ctx.Deadline(); !ok || !d.Equal(deadline) || time.Until(d) > budget {
							t.Fatalf("deadline for %q = %v, want the first list read's deadline %v within %v", cmd, d, deadline, budget)
						}
						<-ctx.Done()
						return 1
					}
					// For initial setup the orientation command follows the
					// debloat step. Catch-up reports its own warning above.
					// Do not charge later boot work, such as E12's /data probe,
					// to the debloat deadline.
					if !tc.catchUp && blocked && strings.Contains(cmd, "wm user-rotation lock") && afterDebloat.IsZero() {
						afterDebloat = time.Now()
					}
					return f.exec(ctx, args, out, stderr)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
					time.Time{}, "", "", &progressor{}); err != nil {
					t.Fatal(err)
				}
				if !blocked || ctx.Err() != nil || afterDebloat.IsZero() || afterDebloat.Sub(deadline) > time.Second {
					t.Fatalf("blocked=%v, boot error=%v, next boot step at %v (debloat deadline %v)", blocked, ctx.Err(), afterDebloat, deadline)
				}
			})
			if f.countExact(list) != 2 || f.count("pm disable-user") != tc.wantDisable || f.countExact(disabled) != tc.wantChecks {
				t.Fatalf("unexpected commands around the timeout: %q", f.cmds)
			}
			meta := m.Root.InstanceMeta(inst.Index)
			if meta.Has(guesttune.PreinstalledVersionKey) || jsonTruthy(meta.Get("initialized")) != tc.catchUp {
				t.Fatalf("unexpected record after timeout: %v", meta)
			}
			items := meta.Get("initErrors").Items()
			var msg string
			if tc.catchUp {
				msg = strings.Join(warnings.Messages(), "\n")
				if len(items) != 0 || !strings.Contains(msg, "补做没做完") {
					t.Fatalf("catch-up: initErrors=%v, warnings=%q", items, msg)
				}
			} else {
				if len(items) != 1 || f.index("wm user-rotation lock") <= f.index(tc.block) {
					t.Fatalf("initErrors=%v, commands=%q", items, f.cmds)
				}
				msg, _ = items[0].Str()
			}
			if !strings.Contains(msg, "超时") {
				t.Errorf("missing timeout in %q", msg)
			}
			if tc.block != list && (!strings.Contains(msg, youtube) || !strings.Contains(msg, gmail) || strings.Contains(msg, already)) {
				t.Errorf("wrong unverified packages in %q", msg)
			}
		})
	}
}

// A marker left by an interrupted start is not evidence of a guest reboot.
// Only the changed boot ID on the same QEMU allows the catch-up on adoption.
func TestStartNextDebloatAfterGuestReboot(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	if err := r.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	fastDebloatWait(t)
	const gmail = "com.google.android.gm"
	f := &nextBootFake{packages: []string{gmail}}
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		if cmd := args[len(args)-1]; strings.HasPrefix(cmd, "pm list packages") || strings.HasPrefix(cmd, "pm disable-user") {
			return f.exec(ctx, args, out, stderr)
		}
		return fakeAdbInProcess(ctx, args, out, stderr)
	}
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, 21060, false, "")
	savedFind, savedWait, savedScan, savedGuest := startFindQemu, waitBootFindQemu, qemuScan, guestBootRead
	t.Cleanup(func() {
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead = savedFind, savedWait, savedScan, savedGuest
	})
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = startFindQemu
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	s := &startRun{t: t, m: m, i: i, q: q}
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA, NextRootOff: true})
	start := func(id string) {
		t.Helper()
		s.guestBoot(id)
		res, err := s.start(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if res.Launched || res.FirstBoot {
			t.Fatalf("expected adoption of an initialized instance: %+v", res)
		}
	}
	for _, owed := range []bool{false, true} {
		if owed {
			s.owedMarker()
		}
		start(testBootA)
		if f.listCalls != 0 || f.count("pm disable-user") != 0 || r.InstanceMeta(i).Has(guesttune.PreinstalledVersionKey) {
			t.Fatalf("same boot (marker=%v) ran catch-up: %q", owed, f.cmds)
		}
	}
	start(testBootB)
	v, ok := r.InstanceMeta(i).Get(guesttune.PreinstalledVersionKey).Int()
	if !ok || v != guesttune.PreinstalledVersion || f.countExact("pm disable-user --user 0 "+gmail) != 1 {
		t.Fatalf("reboot: version=%d (%v), commands=%q", v, ok, f.cmds)
	}
}
