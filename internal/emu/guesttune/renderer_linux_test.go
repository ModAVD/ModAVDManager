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
