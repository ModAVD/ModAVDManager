package hostlaunch

import (
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
)

func TestHostFrameGenerationDoesNotReachEngine(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := []string{"modavd_host_frame_generation=1", "MODAVD_HOST_FRAME_GENERATION_NVIDIA=1", "OTHER=value", "modavd_host_super_resolution=2160p", "MODAVD_HOST_SUPER_RESOLUTION_MODE=x"}
	for _, k := range []engine.Kind{engine.Classic, engine.Next} {
		got, err := Environment(r, base, k, 8, r.ShaderCacheDir(), "MODAVD_HOST_FRAME_GENERATION_SYNC_PAINT=1")
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range got {
			if strings.HasPrefix(strings.ToUpper(v), "MODAVD_HOST_FRAME_GENERATION=") ||
				strings.HasPrefix(strings.ToUpper(v), "MODAVD_HOST_FRAME_GENERATION_NVIDIA=") ||
				strings.HasPrefix(strings.ToUpper(v), "MODAVD_HOST_FRAME_GENERATION_SYNC_PAINT=") || strings.HasPrefix(strings.ToUpper(v), "MODAVD_HOST_SUPER_RESOLUTION") {
				t.Fatalf("host frame setting leaked: %v", got)
			}
		}
	}
}
