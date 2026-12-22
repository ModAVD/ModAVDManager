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
