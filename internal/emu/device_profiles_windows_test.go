//go:build windows

package emu

import (
	"os"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
)

func TestNextDeviceProfileUpdate(t *testing.T) {
	m, _ := opsTestManager(t)
	inst := nextBootInstance(t, m, CreateRequest{})
	update := func(profile string) (*UpdateResult, error) {
		return m.Update(t.Context(), inst.Index, UpdateRequest{DeviceProfile: &profile})
	}
	res, err := update("xiaomi-18")
	if err != nil || res.Instance.Config.DeviceProfile != "xiaomi-18" || res.Applied["device_profile"] != "xiaomi-18" {
		t.Fatalf("update = %+v, %v", res, err)
	}
	if _, err := update("pixel-11-pro reboot"); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("invalid preset accepted: %v", err)
	}
	in, err := m.instance(inst.Index)
	if err != nil || in.DeviceProfile() != "xiaomi-18" {
		t.Fatalf("invalid update changed saved settings: %+v %v", in, err)
	}
	if err := os.WriteFile(instsettings.Path(inst.Dir), []byte("[guest]\nnext_kernelsu = 'off'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	opts, err := m.DeviceOptions(t.Context(), inst.Index)
	if err != nil || opts.ProfileAvailable {
		t.Fatalf("option allowed with KernelSU off: %+v, %v", opts, err)
	}
	if _, err := update("galaxy-a08"); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("changed preset with KernelSU off: %v", err)
	}
	res, err = update(avd.DefaultDeviceProfile)
	if err != nil || res.Instance.Config.DeviceProfile != avd.DefaultDeviceProfile {
		t.Fatalf("restore default: %+v, %v", res, err)
	}
}
