package guesttune

import (
	"context"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestRecheckRendererAfterClearingGPUNames(t *testing.T) {
	dir, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inst := &avd.Instance{Engine: engine.Next, Config: avd.NewIni()}
	inst.Config.Set("hw.gpu.mode", "software")
	if err := dir.UpdateInstanceMeta(inst.Index, map[string]*jsonord.Value{
		"gpuMode":  jsonord.NewString("host"),
		"renderer": jsonord.NewString("original"),
	}); err != nil {
		t.Fatal(err)
	}
	output := "GLES: Custom vendor, Custom GPU, OpenGL ES 3.2"
	service := Service{Root: dir, Log: logx.New(), Shell: func(context.Context, int, string, time.Duration) adb.Result {
		return adb.Result{Out: output}
	}}
	for _, key := range []string{"modavd.gl_vendor", "modavd.gl_renderer"} {
		inst.Config.Set(key, "Custom GPU")
		service.RecheckRenderer(t.Context(), inst, instsettings.Defaults())
		meta := dir.InstanceMeta(inst.Index)
		renderer, _ := meta.Get("renderer").Str()
		mode, _ := meta.Get("gpuMode").Str()
		if renderer != "original" || mode != "host" {
			t.Fatalf("%s replaced the previous detection: %q %q", key, renderer, mode)
		}
		inst.Config.Set(key, "")
	}
	inst.Config.Set("modavd.soc_model", "Custom CPU")
	output = "GLES: Mesa, llvmpipe, OpenGL ES 3.2"
	service.RecheckRenderer(t.Context(), inst, instsettings.Defaults())
	meta := dir.InstanceMeta(inst.Index)
	renderer, _ := meta.Get("renderer").Str()
	mode, _ := meta.Get("gpuMode").Str()
	software, _ := meta.Get("softwareRenderer").BoolVal()
	if renderer != output || mode != "software" || !software {
		t.Fatalf("missed software renderer: %q %q %t", renderer, mode, software)
	}
}

// TestRecheckRendererAfterABackendChange: the backend counts like the render mode. An instance nobody chose one for is not
// read again, whatever version recorded it.
func TestRecheckRendererAfterABackendChange(t *testing.T) {
	dir, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inst := &avd.Instance{Engine: engine.Next, Config: avd.NewIni()}
	inst.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64/")
	inst.Config.Set("hw.gpu.mode", "host")
	if err := dir.UpdateInstanceMeta(inst.Index, map[string]*jsonord.Value{
		"gpuMode":  jsonord.NewString("host"),
		"renderer": jsonord.NewString("angle"),
	}); err != nil {
		t.Fatal(err)
	}
	reads, output := 0, ""
	service := Service{Root: dir, Log: logx.New(), Shell: func(context.Context, int, string, time.Duration) adb.Result {
		reads++
		return adb.Result{Out: output}
	}}
	const angle, llvmpipe = "GLES: Google, ANGLE (AMD, Vulkan 1.3), OpenGL ES 3.2", "GLES: Google, Android Emulator OpenGL ES Translator (llvmpipe), OpenGL ES 3.2"
	for _, step := range []struct {
		choice, output string
		reads          int
		renderer       string
		software       bool
		recorded       string
	}{
		{"", angle, 0, "angle", false, ""},
		{"opengl", llvmpipe, 1, llvmpipe, true, "opengl"},
		{"opengl", angle, 1, llvmpipe, true, "opengl"},
		{"vulkan", "", 2, llvmpipe, true, "opengl"}, // a read without a renderer leaves the record alone
		{"vulkan", angle, 3, angle, false, "vulkan"},
		{"", angle, 4, angle, false, ""},
		{"", llvmpipe, 4, angle, false, ""},
	} {
		inst.Config.Set("modavd.graphicsBackend", step.choice)
		output = step.output
		service.RecheckRenderer(t.Context(), inst, instsettings.Defaults())
		meta := dir.InstanceMeta(inst.Index)
		renderer, _ := meta.Get("renderer").Str()
		software, _ := meta.Get("softwareRenderer").BoolVal()
		recorded, _ := meta.Get("graphicsBackend").Str()
		if reads != step.reads || renderer != step.renderer || software != step.software || recorded != step.recorded {
			t.Fatalf("%+v: %d reads, %q %t %q", step, reads, renderer, software, recorded)
		}
	}
}
