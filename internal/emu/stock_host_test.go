//go:build !windows

package emu

import (
	"encoding/binary"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/hostsched"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// stockInstance registers instance 3 with the stock image of this host; nothing of it is ever started.
func stockInstance(t *testing.T) (*Manager, int) {
	t.Helper()
	p := root.CurrentPlatform()
	if !adb.OwnershipSupported || !p.Supported() {
		t.Skip("no instance lifecycle on this host")
	}
	m := bootTestManager(t)
	const i = 3
	if err := os.MkdirAll(avd.Dir(m.Root, i), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "target=" + p.TargetAPI + "\nimage.sysdir.1=" + p.SystemImageDir + "/\nabi.type=" + p.GuestABI + "\nhw.cpu.arch=" + p.GuestArch + "\ntag.id=google_apis_playstore\n"
	for _, path := range []string{avd.IniPath(m.Root, i), avd.ConfigPath(m.Root, i)} {
		if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
		root.InstanceEngineKey: jsonord.NewString(string(engine.Next)),
	}); err != nil {
		t.Fatal(err)
	}
	injectQemuSnapshotError(t, nil)
	return m, i
}

// treeContent is every file below dir with its content, and every directory.
func treeContent(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, path := range gateTree(t, dir) {
		st, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.IsDir() {
			files[path] = "directory"
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = string(b)
	}
	return files
}

// TestStockInstanceGatesAreDeclared: an action is refused as unsupported exactly when engine_caps says so, and a
// refused one leaves the root as it was.
func TestStockInstanceGatesAreDeclared(t *testing.T) {
	m, i := stockInstance(t)
	info, err := m.Info(t.Context(), i)
	if err != nil {
		t.Fatal(err)
	}
	caps := *info.EngineCaps
	on, profile := true, avd.DeviceProfiles()[0].ID
	appRoot := func(action string) func() error {
		return func() error { _, err := m.AppRoot(t.Context(), i, action); return err }
	}
	for _, tc := range []struct {
		name     string
		declared bool
		call     func() error
	}{
		{"app root status", caps.AppRoot, appRoot("status")},
		{"app root on", caps.AppRoot, appRoot("on")},
		{"app root off", caps.AppRoot, appRoot("off")},
		{"app root auto", caps.AppRoot, appRoot("auto")},
		{"compact", caps.Disk.Compact, func() error { _, err := m.DiskCompact(t.Context(), i); return err }},
		{"trim", caps.Disk.Trim, func() error { _, err := m.DiskTrim(t.Context(), i); return err }},
		{"disk info", caps.Disk.Info, func() error { _, err := m.DiskInfo(t.Context(), i); return err }},
		{"disk details", caps.Disk.Info, func() error { _, err := m.DiskDetails(t.Context(), i); return err }},
		{"window fps", caps.WindowFPS, func() error { _, err := m.Update(t.Context(), i, UpdateRequest{ShowWindowFPS: &on}); return err }},
		{"play store install", caps.PlayStore, func() error { return m.PlayStoreCheck(i, "install") }},
		{"play store uninstall", caps.PlayStore, func() error { return m.PlayStoreCheck(i, "uninstall") }},
		{"gsf id", caps.PlayStore, func() error { _, err := m.PlayStoreGSFID(t.Context(), i); return err }},
		{"force stop", caps.ForceStop, func() error { _, err := m.Stop(t.Context(), i, StopOptions{Force: true}); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := treeContent(t, m.Root.Dir)
			err := tc.call()
			if got := errs.CodeOf(err) == errs.Unsupported; got == tc.declared {
				t.Fatalf("declared %v, but the call answers %v", tc.declared, err)
			}
			if !tc.declared && !maps.Equal(before, treeContent(t, m.Root.Dir)) {
				t.Fatal("a refused call changed the root")
			}
		})
	}
	// The image has the store, whatever the manager can do about it.
	if r, err := m.PlayStore(t.Context(), i, "status"); err != nil || r.State != "built-in" || !r.Installed {
		t.Errorf("play store status: %+v, %v", r, err)
	}
	// device_profile says that the platform can do it; this root has no KernelSU files, so choosing one is refused
	// either way. Going back to the default always works.
	if _, err := m.Update(t.Context(), i, UpdateRequest{DeviceProfile: &profile}); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("profile without its files: %v", err)
	}
	reset := avd.DefaultDeviceProfile
	if _, err := m.Update(t.Context(), i, UpdateRequest{DeviceProfile: &reset}); err != nil {
		t.Errorf("reset: %v", err)
	}
}

// TestStockDiskInfo reads the sizes of a stopped instance's data disk without changing it.
func TestStockDiskInfo(t *testing.T) {
	m, i := stockInstance(t)
	const logical = 64 << 20
	header := make([]byte, 32)
	binary.BigEndian.PutUint32(header, 0x514649fb)
	binary.BigEndian.PutUint32(header[20:], 16)
	binary.BigEndian.PutUint64(header[24:], logical)
	dir := avd.Dir(m.Root, i)
	overlay := filepath.Join(dir, "userdata.img.qcow2")
	for path, data := range map[string][]byte{overlay: header, filepath.Join(dir, "userdata.img"): nil} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, logical); err != nil {
			t.Fatal(err)
		}
	}
	tool := filepath.Join(m.Root.CoreDir(), "qemu-img")
	if err := os.MkdirAll(filepath.Dir(tool), 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n[ \"$1 $2 $3\" = \"check --output=json " + overlay + "\" ] || exit 9\n" +
		`echo '{"format":"qcow2","check-errors":0,"allocated-clusters":0,"total-clusters":1024}'` + "\n"
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := m.DiskInfo(t.Context(), i)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Warnings) != 0 || info.LogicalBytes != logical || info.OnDiskBytes == nil || *info.OnDiskBytes >= logical ||
		info.Sparse == nil || !*info.Sparse || info.AllocatedBytes == nil || info.Backing == nil || info.Backing.Sparse == nil {
		t.Fatalf("disk info: %+v", info)
	}
	details, err := m.DiskDetails(t.Context(), i)
	if err != nil || len(details.Warnings) != 0 || details.OnDiskBytes == nil || details.Backing == nil {
		t.Fatalf("details: %+v, %v", details, err)
	}
	row, err := m.Info(t.Context(), i)
	if err != nil || row.DataSpace.HostBytes < 0 {
		t.Fatalf("host_bytes: %+v, %v", row.DataSpace, err)
	}
	if st, err := os.Stat(overlay); err != nil || st.Size() != logical {
		t.Fatalf("the disk changed: %v", err)
	}
}

func TestCCDStockNextUpdate(t *testing.T) {
	m, i := stockInstance(t)
	choice := "auto"
	if !engine.SupportsCCDAffinity(engine.Next.Runtime().Process) {
		before := treeContent(t, m.Root.Dir)
		if _, err := m.Update(t.Context(), i, UpdateRequest{CCDAffinity: &choice}); errs.CodeOf(err) != errs.Unsupported || !maps.Equal(before, treeContent(t, m.Root.Dir)) {
			t.Fatal("unsupported platform accepted a CCD edit", err)
		}
		return
	}
	dir := avd.Dir(m.Root, i)
	if err := instsettings.Save(dir, engine.Next, [][2]string{{instsettings.KeyCCDAffinity, "12"}}); err != nil {
		t.Fatal(err)
	}
	read, err := m.Info(t.Context(), i)
	if err != nil || read.Config.CCDAffinity != "12" || read.CCD != nil {
		t.Fatal("saved offline preference", err)
	}
	bad := "64"
	cpu := 2
	if _, err := m.Update(t.Context(), i, UpdateRequest{CCDAffinity: &bad, CPU: &cpu}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatal("invalid group", err)
	}
	if s, _ := instsettings.Load(dir, nil); s.CCDAffinity != "12" {
		t.Fatal("invalid update changed preference")
	}
	res, err := m.Update(t.Context(), i, UpdateRequest{CCDAffinity: &choice, CPU: &cpu})
	if err != nil || res.Applied["ccd_affinity"] != "auto" || res.Instance.Config.CPU != cpu || res.AppliesNextBoot {
		t.Fatal("reset with CPU change", res, err)
	}
	if len(hostsched.CCDOptions()) < 2 {
		if res.Instance.Config.CCDAffinity != "" {
			t.Fatal("setting still visible with no groups")
		}
		return
	}
	for _, choice := range []string{"off", "1", "balanced", "0", "auto"} {
		res, err := m.Update(t.Context(), i, UpdateRequest{CCDAffinity: &choice})
		if err != nil || res.Instance.Config.CCDAffinity != choice || res.Instance.CCD != nil || res.AppliesNextBoot {
			t.Fatal(choice, err)
		}
	}
}
