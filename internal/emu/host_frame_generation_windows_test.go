//go:build windows

package emu

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/hostframegen"
)

func TestNextHostFrameGenerationUpdate(t *testing.T) {
	m, _ := opsTestManager(t)
	inst := nextBootInstance(t, m, CreateRequest{})
	on, off := true, false
	if _, err := m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGeneration: &on}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("enabled without marker: %v", err)
	}
	layout := m.Root.WindowProgramLayout()
	if err := os.MkdirAll(layout.Dir, 0755); err != nil {
		t.Fatal(err)
	}
	binary := []byte("synthetic compatible Fishtank")
	if err := os.WriteFile(layout.Exe(), binary, 0600); err != nil {
		t.Fatal(err)
	}
	runtimeBytes := []byte("synthetic FSR DLL")
	for _, name := range []string{"amd_fidelityfx_loader_dx12.dll", "amd_fidelityfx_framegeneration_dx12.dll"} {
		if err := os.WriteFile(filepath.Join(layout.Dir, name), runtimeBytes, 0600); err != nil {
			t.Fatal(err)
		}
	}
	marker := []byte(fmt.Sprintf(`{"schema":1,"feature":"host-frame-generation","sha256":"%x","backend":"fsr3.1.6","fsr_loader_sha256":"%x","fsr_framegeneration_sha256":"%x"}`, sha256.Sum256(binary), sha256.Sum256(runtimeBytes), sha256.Sum256(runtimeBytes)))
	if err := os.WriteFile(filepath.Join(layout.Dir, hostframegen.MarkerName), marker, 0600); err != nil {
		t.Fatal(err)
	}
	res, err := m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGeneration: &on})
	if err != nil || res.Applied["host_frame_generation"] != on || !res.Instance.Config.HostFrameGeneration || !res.Instance.Config.HostFrameGenerationAvailable || res.AppliesNextBoot {
		t.Fatalf("matching capability update: %+v %v", res, err)
	}
	if !hostframegen.Enabled(m.Root.InstanceMeta(inst.Index)) {
		t.Fatal("preference missing")
	}
	if err := os.WriteFile(layout.Exe(), []byte("changed window binary"), 0600); err != nil {
		t.Fatal(err)
	}
	res, err = m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGeneration: &off})
	if err != nil || res.Instance.Config.HostFrameGeneration || res.Instance.Config.HostFrameGenerationAvailable || res.AppliesNextBoot {
		t.Fatalf("cannot disable after downgrade: %+v %v", res, err)
	}
}
