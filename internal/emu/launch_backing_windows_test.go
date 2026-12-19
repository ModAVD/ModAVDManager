//go:build windows

package emu

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

func TestNextColdLaunchStopsBeforeUsingStaleSharedBacking(t *testing.T) {
	m, fake, i, dir, imageDir := nextCloneSetup(t)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := strictEngine(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.checkBootSharedOverlays(t.Context(), in, spec); err != nil {
		t.Fatalf("first boot without an overlay: %v", err)
	}
	overlay := "encryptionkey.img.qcow2"
	overlayPath := filepath.Join(dir, overlay)
	base := filepath.Join(imageDir, "encryptionkey.img")
	writeTestFile(t, base, "opaque base fixture")
	writeTestFile(t, overlayPath, "opaque overlay fixture")
	writeTestFile(t, filepath.Join(dir, spec.DataDiskOverlay()), "opaque data fixture")
	fake.backing[overlay] = base
	if err := m.checkBootSharedOverlays(t.Context(), in, spec); err != nil {
		t.Fatalf("working shared backing: %v", err)
	}
	old := filepath.Join(t.TempDir(), "old root")
	rel, err := filepath.Rel(m.Root.Dir, base)
	if err != nil {
		t.Fatal(err)
	}
	fake.backing[overlay] = filepath.Join(old, rel)
	setup := m.setupMarkerPath(i)
	writeTestFile(t, setup, "existing setup marker")
	regPath := avd.IniPath(m.Root, i)
	reg, err := avd.ReadIni(regPath)
	if err != nil {
		t.Fatal(err)
	}
	savedFind := startFindQemu
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil }
	t.Cleanup(func() { startFindQemu = savedFind })
	for _, p := range []string{filepath.Join(old, root.AvdDir, in.Name+".avd"), dir} {
		reg.Set("path", p)
		if err := avd.WriteIni(regPath, reg); err != nil {
			t.Fatal(err)
		}
		paths := []string{m.Root.MetadataPath(), regPath, avd.ConfigPath(m.Root, i), setup, overlayPath, filepath.Join(dir, spec.DataDiskOverlay())}
		before := make([][]byte, len(paths))
		for j, path := range paths {
			before[j], err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, err := m.Start(t.Context(), i, StartOptions{}); errs.CodeOf(err) != errs.PrecheckFailed ||
			!strings.Contains(err.Error(), "已停止开机以保留原文件") {
			t.Fatalf("must block stale backing, even after manually correcting the INI: %v", err)
		}
		for j, path := range paths {
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before[j], got) {
				t.Errorf("preflight changed %s: %v", path, err)
			}
		}
	}
	if err := m.Root.EditInstanceMeta(i, func(o *jsonord.Obj) error {
		o.Set("initialized", jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(overlayPath); err != nil {
		t.Fatal(err)
	}
	if err := m.checkBootSharedOverlays(t.Context(), in, spec); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("missing overlay of initialized instance was not blocked: %v", err)
	}
	if err := os.Remove(base); err != nil {
		t.Fatal(err)
	}
	if err := m.checkBootSharedOverlays(t.Context(), in, spec); err != nil {
		t.Fatalf("profile without an optional shared base was blocked: %v", err)
	}
	if calls := fake.ran("rebase"); len(calls) != 0 {
		t.Errorf("preflight rewrote an overlay: %v", calls)
	}
}
