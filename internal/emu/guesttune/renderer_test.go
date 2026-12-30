package guesttune

import (
	"modavd/internal/engine"
	"strings"
	"testing"
)

func TestParseRenderer(t *testing.T) {
	out := "------------RE GLES------------\r\nGLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0\r\n"
	want := "GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0"
	if got := parseRenderer(out); got != want {
		t.Errorf("parseRenderer = %q", got)
	}
	if got := parseRenderer("------------RE GLES------------"); got != "" {
		t.Errorf("header only: %q", got)
	}
	sw := parseRenderer("  GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (Google SwiftShader), OpenGL ES 3.0")
	if !strings.Contains(strings.ToLower(sw), "swiftshader") {
		t.Errorf("swiftshader line: %q", sw)
	}
	// Android 17 composes with Vulkan (ModAVD/ModAVD#1079).
	if got := parseRenderer("  Name: Virtio-GPU GFXStream (AMD Radeon(TM) 8060S Graphics)\n"); got != "Vulkan: Virtio-GPU GFXStream (AMD Radeon(TM) 8060S Graphics)" {
		t.Errorf("Vulkan device: %q", got)
	}
	if got := parseRenderer("  Name:\n"); got != "" {
		t.Errorf("no name: %q", got)
	}
}

// TestIsSoftwareRenderer (ModAVD/ModAVD#612): the new engine's software rendering is lavapipe (llvmpipe), the
// classic one's SwiftShader; a hardware driver's own string is not software.
func TestIsSoftwareRenderer(t *testing.T) {
	for in, want := range map[string]bool{
		"GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (Google SwiftShader), OpenGL ES 3.0":                       true,
		"GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (lavapipe (Mesa 24.2)), OpenGL ES 3.2":                     true,
		"GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (llvmpipe (Mesa 24.2)), OpenGL ES 3.2":                     true,
		"GLES: Google (NVIDIA Corporation), Android Emulator OpenGL ES Translator (NVIDIA GeForce RTX 4080/PCIe/SSE2), OpenGL ES 3.0": false,
		"GLES: Google (Intel), Android Emulator OpenGL ES Translator (Intel(R) UHD Graphics), OpenGL ES 3.2":                          false,
		"Vulkan: Virtio-GPU GFXStream (llvmpipe (LLVM 21.1.2, 256 bits))":                                                             true,
		"Vulkan: Virtio-GPU GFXStream (AMD Radeon(TM) 8060S Graphics)":                                                                false,
		"": false,
	} {
		if got := isSoftwareRenderer(in); got != want {
			t.Errorf("isSoftwareRenderer(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestRendererRecordStale(t *testing.T) {
	for _, tc := range []struct {
		name           string
		kind           engine.Kind
		renderer       string
		software       bool
		recorded, mode string
		// the graphics backend recorded and chosen now
		recordedGraphics, graphics string
		want                       bool
	}{
		{"same setting", engine.Next, "GLES: x", false, "host", "host", "", "", false},
		{"case and space", engine.Next, "GLES: x", false, " Host ", "host", "", "", false},
		{"setting changed", engine.Next, "GLES: x", true, "host", "software", "", "", true},
		{"no setting recorded", engine.Next, "GLES: x", true, "", "host", "", "", true},
		{"nothing recorded", engine.Next, "", false, "", "host", "", "", false},
		{"classic ignores the setting", engine.Classic, "GLES: x", true, "", "host", "", "", false},
		{"same backend", engine.Next, "GLES: x", false, "host", "host", "opengl", "opengl", false},
		{"backend chosen since", engine.Next, "GLES: x", false, "host", "host", "", "opengl", true},
		{"backend changed", engine.Next, "GLES: x", false, "host", "host", "opengl", "vulkan", true},
		{"backend without a renderer", engine.Next, "", false, "host", "host", "", "opengl", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RendererRecordStale(tc.kind, tc.renderer, tc.software, tc.recorded, tc.mode, tc.recordedGraphics, tc.graphics); got != tc.want {
				t.Errorf("RendererRecordStale(%q, %q, %v, %q, %q, %q, %q) = %v, want %v",
					tc.kind, tc.renderer, tc.software, tc.recorded, tc.mode, tc.recordedGraphics, tc.graphics, got, tc.want)
			}
		})
	}
}
