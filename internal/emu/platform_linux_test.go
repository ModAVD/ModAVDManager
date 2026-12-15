//go:build linux && amd64

package emu

import (
	"errors"
	"os"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestLinuxClassicPreflight(t *testing.T) {
	if _, failed := firstBlockingFailure([]CheckItem{{ID: "disk", Blocking: true}}); !failed {
		t.Fatal("unknown free space permitted a boot")
	}
	const usable = "KVM (version 12) is installed and usable."
	for _, tc := range []struct {
		exit   int
		output string
		ready  bool
	}{
		{0, "accel:\n0\n" + usable + "\naccel", true},
		{0, "KVM is installed and usable", true},
		{1, usable, false},
		{0, "accel:\n1\n" + usable + "\naccel", false},
		{0, "KVM is not usable.", false},
		{0, "WHPX is installed and usable", false},
	} {
		if got := parseAccelCheck(tc.exit, tc.output); got.OK != tc.ready {
			t.Errorf("exit %d, %q: %+v", tc.exit, tc.output, got)
		}
	}
	if !root.OfficialEmulatorVersionSupported("37.3.10") || !root.OfficialEmulatorVersionSupported("37.3.10.0") || root.OfficialEmulatorVersionSupported("37.2.13") || root.OfficialEmulatorVersionSupported("") {
		t.Fatal("unexpected Linux emulator revision")
	}
}

func TestLinuxStopRequiresProcessView(t *testing.T) {
	m := bootTestManager(t)
	i := 1
	if _, err := m.Create(t.Context(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	t.Run("unavailable", func(t *testing.T) {
		failure := errs.Wrap(errs.Unsupported, os.ErrPermission, "test: proc unavailable")
		injectQemuSnapshotError(t, failure)
		if res, err := m.Stop(t.Context(), i, StopOptions{}); res != nil || !errors.Is(err, failure) {
			t.Fatalf("stop without process view: %+v, %v", res, err)
		}
		if targets, err := m.StopTargets(t.Context()); targets != nil || !errors.Is(err, failure) {
			t.Fatalf("stop --all without process view: %v, %v", targets, err)
		}
	})
	t.Run("empty", func(t *testing.T) {
		injectQemuSnapshotError(t, nil)
		if res, err := m.Stop(t.Context(), i, StopOptions{}); err != nil || res == nil || res.Method != "already_offline" {
			t.Fatalf("offline stop: %+v, %v", res, err)
		}
		if targets, err := m.StopTargets(t.Context()); err != nil || len(targets) != 0 {
			t.Fatalf("offline stop --all: %v, %v", targets, err)
		}
	})
}
