package cli

import (
	"strings"
	"testing"

	"modavd/internal/components"
)

func TestSetFrameGeneration(t *testing.T) {
	inv, pe := parseArgs([]string{"set", "3", "--frame-generation", "dlss", "--frame-multiplier", "3", "--super-resolution", "1440p"})
	if pe != nil {
		t.Fatal(pe)
	}
	req, err := buildUpdateRequest(inv)
	if c := req.FrameGeneration; err != nil || *c.Backend != "dlss" || *c.Multiplier != 3 || *c.Upscale != "1440p" {
		t.Fatalf("%+v, %v", c, err)
	}
	for _, args := range [][]string{{"--frame-generation", "auto"}, {"--frame-multiplier", "1"}, {"--super-resolution", "4k"}} {
		inv, pe := parseArgs(append([]string{"set", "3"}, args...))
		if pe != nil {
			t.Fatal(pe)
		}
		if _, err := buildUpdateRequest(inv); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestFormatFrameGen(t *testing.T) {
	st := components.FrameGenStatus{Runtimes: []components.FrameGenRuntime{{ID: "fsr", Name: "AMD FSR", Version: "2.4.0", Ready: true}, {ID: "dlss", Name: "NVIDIA DLSS", Version: "2"}}}
	var b strings.Builder
	if formatFrameGen(&b, st); b.Len() != 0 {
		t.Fatalf("a window program without the feature: %s", b.String())
	}
	st.Supported = true
	formatFrameGen(&b, st)
	if got := b.String(); !strings.Contains(got, "✓ AMD FSR 2.4.0") || !strings.Contains(got, "components fetch --frame-generation dlss") {
		t.Fatal(got)
	}
}
