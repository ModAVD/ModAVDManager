//go:build windows

package emu

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/i18n"
	"modavd/internal/testutil"
)

const oldBridgeID = `aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`

func bridgeUpdateFixture(t *testing.T, m *Manager, i int) *StartResult {
	t.Helper()
	dir := avd.Dir(m.Root, i)
	if err := os.MkdirAll(m.bridgePayloadDir(), 0700); err != nil {
		t.Fatal(err)
	}
	for _, f := range bridgePayload {
		if err := os.WriteFile(filepath.Join(m.bridgePayloadDir(), f.name), []byte(f.name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range systemOverlayFiles {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("old "+n), 0600); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := backupBridgeFiles(context.Background(), dir, m.bridgePayloadID())
	if err != nil {
		t.Fatal(err)
	}
	return &StartResult{Launched: true, bridgeSnapshot: snap}
}

func bridgeUpdateHomeScreen(t *testing.T, m *Manager) {
	t.Helper()
	copyTestExe(t, m.Root.AdbExe())
	startFake(t, m.Root.AdbExe(), "server", m.Root.AdbServerPort())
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
	if errs.CodeOf(err) != errs.Timeout || errs.DetailsOf(err)[errs.Reason] != bridgeRecoveryReason || errs.DetailsOf(err)["boot_diag_dir"] != "diag" || !strings.Contains(errs.As(err).Advice, "bridge.log") {
		t.Fatal(err)
	}
	m = New(m.Root, nil) // the manager was reopened
	m.discardUnusedBridgeBackup(i)
	if !m.mustInfo(t, i).BridgeRecovery {
		t.Fatal("missing recovery action")
	}
	if _, err = m.Start(ctx, i, StartOptions{NoBridge: true}); errs.DetailsOf(err)[errs.Reason] != bridgeRecoveryReason {
		t.Fatal(err)
	}
	if err = m.GLES32Check(i, "off"); errs.DetailsOf(err)[errs.Reason] != bridgeRecoveryReason {
		t.Fatal(err)
	}
	if _, err = m.Bridge(ctx, i, "uninstall"); errs.DetailsOf(err)[errs.Reason] != bridgeRecoveryReason {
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
	write(filepath.Join(bridgeBackupDir, "vendor.img.qcow2"), "damaged")
	if _, err = m.RestoreBridge(ctx, i); errs.CodeOf(err) != errs.NotReady || string(read(filepath.Join(dir, "system.img.qcow2"))) != "updated" {
		t.Fatal(err)
	}
	write(filepath.Join(bridgeBackupDir, "vendor.img.qcow2"), "old vendor.img.qcow2")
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
	leftover := filepath.Join(dir, bridgeBackupDir, "system.img.qcow2")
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
	if entries, err := os.ReadDir(filepath.Join(dir, bridgeBackupDir)); !os.IsNotExist(err) {
		t.Fatalf("leftover backup after unlock: %v %v", entries, err)
	}
	if err = os.WriteFile(filepath.Join(m.bridgePayloadDir(), bridgePayload[0].name), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	b := &bridgeBoot{m: m, i: i}
	defer b.finish(nil, nil)
	if b.prepareBackup(ctx) == nil {
		t.Fatal("new payload not eligible")
	}
}

func TestBridgeUpdateBackupCleanup(t *testing.T) {
	m, i := opsTestInstance(t)
	bridgeUpdateFixture(t, m, i)
	backup := filepath.Join(avd.Dir(m.Root, i), bridgeBackupDir)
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
	removeBackupFiles(backup)
	<-done
	if entries, err := os.ReadDir(backup); !os.IsNotExist(err) {
		t.Fatalf("cleanup after brief sharing violation: %v %v", entries, err)
	}
}

func TestBridgeUpdateBackupSpace(t *testing.T) {
	m, i := opsTestInstance(t)
	bridgeUpdateFixture(t, m, i)
	b := &bridgeBoot{m: m, i: i}
	defer b.finish(nil, nil)
	withVar(t, &hostDiskFree, func(string) (uint64, error) { return (minFreeDiskGBToBoot << 30) + 200<<20, nil })
	if b.prepareBackup(context.Background()) != nil || markerExists(filepath.Join(avd.Dir(m.Root, i), bridgeBackupDir)) || m.bridgeRecoveryPending(i) {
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
	snap, err := backupBridgeFiles(context.Background(), dir, res.bridgeSnapshot.Payload)
	if err != nil {
		t.Fatal(err)
	}
	snap.Previous = oldBridgeID
	data, _ := json.Marshal(snap)
	if err := writeOverlayRecord(filepath.Join(dir, bridgePendingFile), string(data)); err != nil {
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
			e := bridgeRecoveryError(3, errs.New(errs.LaunchFailed, "failed").WithAdvice(advice), log)
			en := i18n.Translate(i18n.English, e.Advice)
			if i18n.HasHan(en) || !strings.Contains(en, "Restore the previous execution bridge") || !strings.Contains(en, "modavd bridge 3 restore") || !strings.Contains(en, log) {
				t.Fatalf("untranslated: %q", en)
			}
			e = bridgeRetryError(3, errs.New(errs.LaunchFailed, "failed").WithAdvice(advice), log)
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
		err := bridgeRecoveryError(3, cause, "")
		if errs.DetailsOf(err)[errs.Reason] != reason || errs.DetailsOf(err)[errs.BridgeRecovery] != "true" ||
			!strings.Contains(err.Advice, cause.Advice) || !strings.Contains(err.Advice, "更多操作") {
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
				markerExists(filepath.Join(avd.Dir(m.Root, i), bridgeBackupDir)) != tc.pending ||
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
			if saved := readBridgeSnapshot(avd.Dir(m.Root, i)); saved == nil || saved.Retry {
				t.Fatal("retry was not consumed")
			}
			if err := m.finishBridgeUpdate(i, snap.Previous); err != nil {
				t.Fatal(err)
			}
			guest = oldBridgeID
			bridgeScript = func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
				saved := readBridgeSnapshot(avd.Dir(m.Root, i))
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
				saved := readBridgeSnapshot(dir)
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
				if err == nil || boots != 1 || !m.bridgeRecoveryPending(i) || !markerExists(filepath.Join(dir, bridgeBackupDir)) {
					t.Fatal(err, boots)
				}
				return
			}
			got, _ := os.ReadFile(filepath.Join(dir, "system.img.qcow2"))
			checked, _ := os.ReadFile(filepath.Join(dir, bridgeCheckedFile))
			if err != nil || string(got) != "new" || string(checked) != guest || installs != 1 || boots != 2 || m.bridgeRecoveryPending(i) || markerExists(filepath.Join(dir, bridgeBackupDir)) {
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
	e := s.bootFailure(stopped, dir, i, ctxErr(stopped), "")
	if errs.DetailsOf(e)[errs.Reason] != "stopped" || !strings.Contains(errs.As(e).Advice, "modavd start") {
		t.Fatal(e)
	}
	if retryBridgeBoot(errs.Wrap(errs.Canceled, context.DeadlineExceeded, "timeout")) {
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
		if (err == nil) != ok || boots != want || m.bridgeRecoveryPending(i) == ok || markerExists(filepath.Join(dir, bridgeBackupDir)) == ok {
			t.Fatalf("boot %d want %d err=%v", boots, want, err)
		}
	}
	save := func() {
		t.Helper()
		if err := s.save(dir); err != nil {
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
	if got := readBridgeSnapshot(dir); got == nil || !got.RetryBoot {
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
	if err := s.save(dir); err != nil {
		t.Fatal(err)
	}
	withVar(t, &bridgeFindQemu, func(*Manager, int) (host.Process, bool, error) { return host.Process{PID: 1, Created: 11}, true, nil })
	withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) { return true, "", false })
	withVar(t, &bridgeGuestIDHook, func(*Manager, context.Context, int, bool) string { return s.Payload })
	withVar(t, &startFindQemu, func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil })
	_, err := m.Start(context.Background(), i, StartOptions{})
	saved := readBridgeSnapshot(dir)
	if errs.CodeOf(err) != errs.LaunchFailed || saved == nil || saved.RetryBoot || !markerExists(filepath.Join(dir, bridgeBackupDir)) {
		t.Fatal(err, saved)
	}
}

func TestBridgeUpdateMissingBackup(t *testing.T) {
	m, i := opsTestInstance(t)
	ctx := context.Background()
	dir := avd.Dir(m.Root, i)
	s := bridgeUpdateFixture(t, m, i).bridgeSnapshot
	s.Previous = oldBridgeID
	if err := s.save(dir); err != nil {
		t.Fatal(err)
	}
	removeBackupFiles(filepath.Join(dir, bridgeBackupDir))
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
			saved := readBridgeSnapshot(dir)
			if saved == nil || saved.Retry || saved.RetryBoot != tc.close || reads != 1 || !markerExists(filepath.Join(dir, bridgeBackupDir)) || ctx.Err() != nil {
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
			checked, _ := os.ReadFile(filepath.Join(dir, bridgeCheckedFile))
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
			task := &bridgeBoot{m: s.m, i: s.i, state: bridgeBootState{Round: newRound()}}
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
