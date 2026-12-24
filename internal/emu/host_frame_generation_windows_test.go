//go:build windows

package emu

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

func TestNextDualHostFrameGenerationSelection(t *testing.T) {
	m, _ := opsTestManager(t)
	inst := nextBootInstance(t, m, CreateRequest{})
	layout := m.Root.WindowProgramLayout()
	if err := os.MkdirAll(layout.Dir, 0755); err != nil {
		t.Fatal(err)
	}
	b := []byte("fixture")
	for _, p := range []string{layout.Exe(), filepath.Join(layout.Dir, "amd_fidelityfx_loader_dx12.dll"), filepath.Join(layout.Dir, "amd_fidelityfx_framegeneration_dx12.dll"), filepath.Join(layout.Dir, "libxess_fg.dll"), filepath.Join(layout.Dir, "libxell.dll")} {
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	d := fmt.Sprintf("%x", sha256.Sum256(b))
	marker := fmt.Sprintf(`{"schema":1,"feature":"host-frame-generation","backend":"dual","sha256":"%s","fsr_loader_sha256":"%s","fsr_framegeneration_sha256":"%s","xess_fg_sha256":"%s","xess_ll_sha256":"%s"}`, d, d, d, d, d)
	if err := os.WriteFile(filepath.Join(layout.Dir, hostframegen.MarkerName), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"xess", "fsr", "off"} {
		res, err := m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGenerationBackend: &backend})
		if err != nil {
			t.Fatal(err)
		}
		if res.Instance.Config.HostFrameGenerationBackend != backend || len(res.Instance.Config.HostFrameGenerationBackends) != 2 || res.Applied["host_frame_generation_backend"] != backend || res.Instance.Config.HostFrameGeneration != (backend != "off") || res.AppliesNextBoot {
			t.Fatalf("selection %s failed: %+v", backend, res)
		}
	}
	invalid := "bad"
	if _, err := m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGenerationBackend: &invalid}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(layout.Dir, "libxell.dll")); err != nil {
		t.Fatal(err)
	}
	xess := "xess"
	if _, err := m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGenerationBackend: &xess}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatal(err)
	}
}

func TestNextXeSSMultiplierSelection(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	m, _ := opsTestManager(t)
	inst := nextBootInstance(t, m, CreateRequest{})
	layout := m.Root.WindowProgramLayout()
	if err := os.MkdirAll(layout.Dir, 0755); err != nil {
		t.Fatal(err)
	}
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layout.Exe(), b, 0600); err != nil {
		t.Fatal(err)
	}
	payload := []byte("fixture runtime")
	for _, name := range []string{"libxess_fg.dll", "libxell.dll", "amd_fidelityfx_loader_dx12.dll", "amd_fidelityfx_framegeneration_dx12.dll"} {
		if err := os.WriteFile(filepath.Join(layout.Dir, name), payload, 0600); err != nil {
			t.Fatal(err)
		}
	}
	exeDigest, digest := fmt.Sprintf("%x", sha256.Sum256(b)), fmt.Sprintf("%x", sha256.Sum256(payload))
	marker := fmt.Sprintf(`{"schema":1,"feature":"host-frame-generation","backend":"dual","sha256":"%s","fsr_loader_sha256":"%s","fsr_framegeneration_sha256":"%s","xess_fg_sha256":"%s","xess_ll_sha256":"%s","xess_capabilities_query":true}`, exeDigest, digest, digest, digest, digest)
	if err := os.WriteFile(filepath.Join(layout.Dir, hostframegen.MarkerName), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := m.Info(t.Context(), inst.Index)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Config.HostFrameGenerationPending || len(info.Config.HostFrameGenerationBackends) != 0 || info.Config.HostFrameGenerationBackend != "off" {
		t.Fatalf("cold configuration did not expose unknown capability: %+v", info.Config)
	}
	// Explicit selection validates synchronously. Wait for the same receipt
	// here without inventing a capability or bypassing the native fixture.
	_, _ = hostframegen.Options(layout.Exe())
	info, err = m.Info(t.Context(), inst.Index)
	if err != nil || info.Config.HostFrameGenerationPending {
		t.Fatalf("background capability not visible: %+v %v", info.Config, err)
	}
	if !slices.Equal(info.Config.HostFrameGenerationMultipliersByBackend["xess"], []int{2, 3, 4}) || !slices.Equal(info.Config.HostFrameGenerationMultipliersByBackend["fsr"], []int{2}) || len(info.Config.HostFrameGenerationMultipliers) != 0 {
		t.Fatalf("unexpected off config: %+v", info.Config)
	}
	backend, value := "xess", 4
	res, err := m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGenerationBackend: &backend, HostFrameGenerationMultiplier: &value})
	if err != nil || res.Instance.Config.HostFrameGenerationMultiplier != 4 || !slices.Equal(res.Instance.Config.HostFrameGenerationMultipliers, []int{2, 3, 4}) {
		t.Fatalf("XeSS update: %+v %v", res, err)
	}
	invalid := 5
	if _, err := m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGenerationMultiplier: &invalid}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("invalid XeSS value accepted: %v", err)
	}
	backend = "fsr"
	if _, err := m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGenerationBackend: &backend, HostFrameGenerationMultiplier: &value}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("invalid FSR value accepted: %v", err)
	}
	res, err = m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGenerationBackend: &backend})
	if err != nil || res.Instance.Config.HostFrameGenerationMultiplier != 2 || !slices.Equal(res.Instance.Config.HostFrameGenerationMultipliers, []int{2}) {
		t.Fatalf("FSR selection reset: %+v %v", res, err)
	}
	backend = "off"
	res, err = m.Update(t.Context(), inst.Index, UpdateRequest{HostFrameGenerationBackend: &backend})
	if err != nil || res.Instance.Config.HostFrameGenerationMultiplier != 2 || len(res.Instance.Config.HostFrameGenerationMultipliers) != 0 {
		t.Fatalf("off selection: %+v %v", res, err)
	}
}
