//go:build windows

package emu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/guest"
	"modavd/internal/testutil"
)

func TestSetupGuestInstallerRunsThroughSu(t *testing.T) {
	m, i := opsTestInstance(t)
	copyTestExe(t, m.Root.AdbExe())
	startFake(t, m.Root.AdbExe(), "server", m.Root.AdbServerPort())
	logPath := filepath.Join(testutil.TempDir(t), "adb.log")
	t.Setenv(fakeAdbEnv, "client")
	t.Setenv(fakeAdbLogEnv, logPath)

	ctx := context.Background()

	// Without bridge marker, setupGuestInstaller is a no-op and does not invoke adb.
	_ = os.Remove(bridgeMarker(m.Root, i))
	m.setupGuestInstaller(ctx, i)
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("non-bridged instance should not run postboot adb commands, err=%v", err)
	}

	// With bridge marker, setupGuestInstaller pushes installerx.sh and executes `sh <remote> postboot` through m.su.
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}
	m.setupGuestInstaller(ctx, i)
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("expected adb invocations after bridge marker: %v", err)
	}
	got := string(raw)
	wantRemote := guest.Remote(guest.InstallerX)
	if !strings.Contains(got, `"push"`) || !strings.Contains(got, wantRemote) {
		t.Fatalf("adb log missing guest script push (%s):\n%s", wantRemote, got)
	}
	wantSu := "su 0 sh -c 'sh " + wantRemote + " postboot'"
	if !strings.Contains(got, wantSu) {
		t.Fatalf("adb log missing m.su postboot execution (%s):\n%s", wantSu, got)
	}
}

func TestUpdateBridgeWithInstallerX(t *testing.T) {
	m, i := opsTestInstance(t)
	copyTestExe(t, m.Root.AdbExe())
	startFake(t, m.Root.AdbExe(), "server", m.Root.AdbServerPort())
	t.Setenv(fakeAdbEnv, "client")
	t.Setenv(fakeAdbLogEnv, filepath.Join(testutil.TempDir(t), "adb.log"))
	t.Setenv(fakeAdbForegroundEnv, "top: topResumedActivity=null\nhome: de.jrpie.android.launcher/de.jrpie.android.launcher.ui.HomeActivity")
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}

	origStart, origGuest, origScript, origBridgeOutdated := bridgeStart, bridgeGuest, bridgeScript, bridgeOutdatedHook
	origOutdated, origInstall := installerXOutdatedHook, installerXInstallHook
	t.Cleanup(func() {
		bridgeStart, bridgeGuest, bridgeScript, bridgeOutdatedHook = origStart, origGuest, origScript, origBridgeOutdated
		installerXOutdatedHook, installerXInstallHook = origOutdated, origInstall
	})

	ctx := context.Background()
	bridgeGuest = func(*Manager, context.Context, int) string { return bridgeProp }

	// 1) Only InstallerX is outdated (bridge up to date): installs InstallerX and reboots once.
	restarts, bridgeRuns, ixInstalls := 0, 0, 0
	bridgeOutdatedHook = func(*Manager, context.Context, int) bool { return false }
	bridgeStart = func(_ *Manager, _ context.Context, _ int, _ StartOptions) (*StartResult, error) {
		restarts++
		return &StartResult{Launched: true}, nil
	}
	bridgeScript = func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
		bridgeRuns++
		return bridgeRun{Code: 0, Last: "updated"}, nil
	}
	installerXOutdatedHook = func(*Manager, context.Context, int) bool { return true }
	installerXInstallHook = func(*Manager, context.Context, int) (bool, error) {
		ixInstalls++
		return true, nil
	}
	res, err := m.updateBridgeLocked(ctx, i, StartOptions{}, &StartResult{Launched: true})
	if err != nil {
		t.Fatalf("installer-only update: %v", err)
	}
	if bridgeRuns != 0 || ixInstalls != 1 || restarts != 1 {
		t.Fatalf("installer-only update: bridgeRuns=%d ixInstalls=%d restarts=%d, want 0/1/1", bridgeRuns, ixInstalls, restarts)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("clean installer-only update should have no warnings, got: %v", res.Warnings)
	}

	// 2) InstallerX install failure warns without rebooting or failing Start.
	restarts, bridgeRuns, ixInstalls = 0, 0, 0
	installerXInstallHook = func(*Manager, context.Context, int) (bool, error) {
		ixInstalls++
		return false, errors.New("boom")
	}
	res, err = m.updateBridgeLocked(ctx, i, StartOptions{}, &StartResult{Launched: true})
	if err != nil {
		t.Fatalf("installer failure should not fail start: %v", err)
	}
	if bridgeRuns != 0 || ixInstalls != 1 || restarts != 0 {
		t.Fatalf("installer failure: bridgeRuns=%d ixInstalls=%d restarts=%d, want 0/1/0", bridgeRuns, ixInstalls, restarts)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "没装上应用安装器 InstallerX-Revived") {
		t.Fatalf("expected failure warning, got: %v", res.Warnings)
	}

	// 3) Both bridge and InstallerX outdated: runs both and performs a single combined cold reboot.
	restarts, bridgeRuns, ixInstalls = 0, 0, 0
	bridgeOutdatedHook = func(*Manager, context.Context, int) bool { return restarts == 0 }
	installerXInstallHook = func(*Manager, context.Context, int) (bool, error) {
		ixInstalls++
		return true, nil
	}
	if _, err := m.updateBridgeLocked(ctx, i, StartOptions{}, &StartResult{Launched: true}); err != nil {
		t.Fatalf("combined update: %v", err)
	}
	if bridgeRuns != 1 || ixInstalls != 1 || restarts != 1 {
		t.Fatalf("combined update: bridgeRuns=%d ixInstalls=%d restarts=%d, want 1/1/1", bridgeRuns, ixInstalls, restarts)
	}
}

func TestInstallAndUpdateBridgeSkipRestartOnInstallerXUnsafe(t *testing.T) {
	m, i := opsTestInstance(t)
	copyTestExe(t, m.Root.AdbExe())
	startFake(t, m.Root.AdbExe(), "server", m.Root.AdbServerPort())
	t.Setenv(fakeAdbEnv, "client")
	t.Setenv(fakeAdbLogEnv, filepath.Join(testutil.TempDir(t), "adb.log"))
	t.Setenv(fakeAdbForegroundEnv, "top: topResumedActivity=null\nhome: de.jrpie.android.launcher/de.jrpie.android.launcher.ui.HomeActivity")
	if err := writeBridgeMarker(m.Root, i); err != nil {
		t.Fatal(err)
	}

	origStart, origGuest, origScript, origBridgeOutdated := bridgeStart, bridgeGuest, bridgeScript, bridgeOutdatedHook
	origOutdated, origInstall := installerXOutdatedHook, installerXInstallHook
	t.Cleanup(func() {
		bridgeStart, bridgeGuest, bridgeScript, bridgeOutdatedHook = origStart, origGuest, origScript, origBridgeOutdated
		installerXOutdatedHook, installerXInstallHook = origOutdated, origInstall
	})

	ctx := context.Background()
	restarts := 0
	bridgeStart = func(_ *Manager, _ context.Context, _ int, _ StartOptions) (*StartResult, error) {
		restarts++
		return &StartResult{Launched: true}, nil
	}
	bridgeScript = func(*Manager, context.Context, int, string, bool) (bridgeRun, error) {
		return bridgeRun{Code: 0, Last: "installed"}, nil
	}
	installerXInstallHook = func(*Manager, context.Context, int) (bool, error) {
		return false, errors.Join(errInstallerXUnsafe, errors.New("unsafe installer apk count after rollback: 2"))
	}

	// 1) New instance path (installBridge): must skip cold boot and report recovery advice.
	bridgeGuest = func(*Manager, context.Context, int) string { return "libndk_translation.so" }
	res, err := m.installBridge(ctx, i, StartOptions{}, &StartResult{Launched: true})
	if err != nil {
		t.Fatalf("installBridge on unsafe: %v", err)
	}
	if restarts != 0 {
		t.Fatalf("installBridge must not cold boot on unsafe state, restarts=%d", restarts)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "状态异常") || !strings.Contains(joined, "modavd bridge") {
		t.Fatalf("installBridge missing unsafe recovery advice in warnings: %q", joined)
	}

	// 2) Upgrade path (updateBridgeLocked), even with bridgeStale=true: must skip cold boot and report recovery advice.
	restarts = 0
	bridgeGuest = func(*Manager, context.Context, int) string { return bridgeProp }
	bridgeOutdatedHook = func(*Manager, context.Context, int) bool { return true }
	installerXOutdatedHook = func(*Manager, context.Context, int) bool { return true }
	res, err = m.updateBridgeLocked(ctx, i, StartOptions{}, &StartResult{Launched: true})
	if err != nil {
		t.Fatalf("updateBridgeLocked on unsafe: %v", err)
	}
	if restarts != 0 {
		t.Fatalf("updateBridgeLocked must not cold boot on unsafe state, restarts=%d", restarts)
	}
	joined = strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "状态异常") || !strings.Contains(joined, "modavd bridge") {
		t.Fatalf("updateBridgeLocked missing unsafe recovery advice in warnings: %q", joined)
	}
}
