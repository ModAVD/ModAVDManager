//go:build windows

package cli

import (
	"strings"
	"testing"

	"modavd/internal/emu"
)

func TestHostFrameGenerationSetDispatch(t *testing.T) {
	for _, value := range []string{"on", "off", "ON", "OFF"} {
		t.Run(value, func(t *testing.T) {
			h := newHarness()
			enabled := strings.EqualFold(value, "on")
			h.fake.update = func(i int, req emu.UpdateRequest) (*emu.UpdateResult, error) {
				if i != 8 || req.HostFrameGeneration == nil || *req.HostFrameGeneration != enabled || req.FPS != nil || req.MemoryMB != nil || req.CPU != nil {
					t.Fatalf("request = %d/%+v", i, req)
				}
				in := sampleInstance(i)
				in.Config.HostFrameGeneration = enabled
				return &emu.UpdateResult{Instance: in, Applied: map[string]any{"host_frame_generation": enabled}}, nil
			}
			result := h.run(t, nil, "set", "8", "--host-frame-generation", value, "--json")
			if result.code != 0 {
				t.Fatalf("CLI = %d/%s", result.code, result.stdout)
			}
			data := envelope(t, result.stdout)["data"].(map[string]any)
			cfg := data["instance"].(map[string]any)["config"].(map[string]any)
			if cfg["host_frame_generation"] != enabled || data["applied"].(map[string]any)["host_frame_generation"] != enabled {
				t.Fatalf("JSON host frame generation lost: %+v", data)
			}
			human := h.run(t, nil, "set", "8", "--host-frame-generation", value)
			if human.code != 0 || !strings.Contains(human.stdout, "宿主补帧下次打开窗口生效") {
				t.Fatalf("human output = %+v", human)
			}
		})
	}
}

func TestInvalidHostFrameGenerationNeverReachesManager(t *testing.T) {
	for _, value := range []string{"true", "false", "maybe", ""} {
		h := newHarness()
		result := h.run(t, nil, "set", "8", "--host-frame-generation", value, "--json")
		if result.code != 2 || len(h.fake.callList()) != 0 {
			t.Fatalf("%q = %+v / %q", value, result, h.fake.callList())
		}
	}
}

func TestHostFrameGenerationBackendCLI(t *testing.T) {
	for _, backend := range []string{"fsr", "xess"} {
		h := newHarness()
		h.fake.update = func(i int, req emu.UpdateRequest) (*emu.UpdateResult, error) {
			if i != 8 || req.HostFrameGenerationBackend == nil || *req.HostFrameGenerationBackend != backend || req.HostFrameGeneration == nil || !*req.HostFrameGeneration {
				t.Fatalf("bad request %+v", req)
			}
			in := sampleInstance(i)
			in.Config.HostFrameGeneration = true
			in.Config.HostFrameGenerationBackend = backend
			return &emu.UpdateResult{Instance: in, Applied: map[string]any{"host_frame_generation": true, "host_frame_generation_backend": backend}}, nil
		}
		res := h.run(t, nil, "set", "8", "--host-frame-generation", backend, "--json")
		if res.code != 0 {
			t.Fatalf("CLI failed %+v", res)
		}
	}
}

func TestHostGraphicsAndTranslatorSingleRequest(t *testing.T) {
	inv, e := parseArgs([]string{"set", "3", "--next-translator", "digitalis",
		"--host-frame-generation", "dlss", "--host-frame-generation-multiplier", "6",
		"--host-super-resolution", "1440p"})
	if e != nil {
		t.Fatal(e)
	}
	req, err := buildUpdateRequest(inv)
	if err != nil || req.NextTranslator == nil || *req.NextTranslator != "digitalis" ||
		req.HostFrameGeneration == nil || !*req.HostFrameGeneration ||
		req.HostFrameGenerationBackend == nil || *req.HostFrameGenerationBackend != "dlss" ||
		req.HostFrameGenerationMultiplier == nil || *req.HostFrameGenerationMultiplier != 6 ||
		req.HostSuperResolution == nil || *req.HostSuperResolution != "1440p" ||
		req.FPS != nil || req.Resolution != nil {
		t.Fatalf("combined request = %+v, %v", req, err)
	}
}
