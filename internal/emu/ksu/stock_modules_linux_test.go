//go:build linux

package ksu

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/instsettings"
)

func TestStockProfileOptIn(t *testing.T) {
	const play = "system-images/android-37.0/google_apis_playstore/x86_64/"
	const on = "[guest]\nnext_kernelsu = \"on\"\n"
	const model = "xiaomi-14"
	for _, tc := range []struct {
		name, file, image, profile string
		optIn, launch              bool
	}{
		{"default", "", play, model, false, false},
		{"automatic", "[guest]\nnext_kernelsu = \"auto\"\n", play, model, false, false},
		{"off", "[guest]\nnext_kernelsu = \"off\"\n", play, model, false, false},
		{"invalid value", "[guest]\nnext_kernelsu = \"maybe\"\n", play, model, false, false},
		{"broken file", on + "[broken\n", play, model, false, false},
		{"non Play", on, "system-images/android-37.0/google_apis/x86_64/", model, false, false},
		{"no profile", on, play, "", true, false},
		{"reset", on, play, avd.DefaultDeviceProfile, true, false},
		{"unknown", on, play, model + " extra", true, false},
		{"selected", on, play, model, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &avd.Instance{Dir: t.TempDir(), Name: "mas_1", Engine: engine.Next, Config: avd.NewIni()}
			in.Config.Set("image.sysdir.1", tc.image)
			in.Config.Set("modavd.deviceProfile", tc.profile)
			if tc.file != "" {
				if err := os.WriteFile(instsettings.Path(in.Dir), []byte(tc.file), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// The shared settings resolver also returns "on" for auto. Only
			// an explicit choice enables the device overrides.
			settings, _ := instsettings.Load(in.Dir, func(string) string { return "" })
			if got := stockKernelSUOptIn(in, settings); got != tc.optIn {
				t.Fatalf("opt-in = %t, want %t", got, tc.optIn)
			}
			if got := SelectStockModules(in, settings); got.Profile != tc.launch || got.Linker {
				t.Fatalf("modules = %+v, want profile = %t", got, tc.launch)
			}
			in.Config.Set("modavd.gl_renderer", "Custom GPU")
			if SelectStockModules(in, settings).Profile != tc.optIn {
				t.Fatal("device names must require opt-in but not a model")
			}
		})
	}
}

func TestStockLinkerOptIn(t *testing.T) {
	const play = "system-images/android-37.0/google_apis_playstore/x86_64/"
	const on = "next_kernelsu = \"on\"\n"
	const alias = "next_linker_alias = true\n"
	for _, tc := range []struct {
		name, settings, image, abi string
		want                       bool
	}{
		{"enabled", on + alias, play, "x86_64", true},
		{"default", "", play, "x86_64", false},
		{"kernel only", on, play, "x86_64", false},
		{"no kernel", alias, play, "x86_64", false},
		{"kernel auto", "next_kernelsu = \"auto\"\n" + alias, play, "x86_64", false},
		{"kernel off", "next_kernelsu = \"off\"\n" + alias, play, "x86_64", false},
		{"invalid", on + alias + "[broken\n", play, "x86_64", false},
		{"non Play", on + alias, "system-images/android-37.0/google_apis/x86_64/", "x86_64", false},
		{"other ABI", on + alias, play, "arm64-v8a", false},
		{"other API", on + alias, strings.Replace(play, "37.0", "36.0", 1), "x86_64", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &avd.Instance{Dir: t.TempDir(), Engine: engine.Next, Config: avd.NewIni()}
			in.Config.Set("image.sysdir.1", tc.image)
			in.Config.Set("abi.type", tc.abi)
			if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[guest]\n"+tc.settings), 0600); err != nil {
				t.Fatal(err)
			}
			s, _ := instsettings.Load(in.Dir, func(string) string { return "" })
			if got := SelectStockModules(in, s); got.Linker != tc.want || got.Profile {
				t.Fatalf("modules = %+v, want linker = %v", got, tc.want)
			}
		})
	}
}

func TestStockModulesTogether(t *testing.T) {
	in := &avd.Instance{Dir: t.TempDir(), Engine: engine.Next, Config: avd.NewIni()}
	in.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64/")
	in.Config.Set("modavd.deviceProfile", "xiaomi-14")
	for _, kernel := range []string{"on", "auto", "off"} {
		config := "[guest]\nnext_kernelsu = '" + kernel + "'\nnext_translator = 'digitalis'\nnext_linker_alias = true\n"
		if err := os.WriteFile(instsettings.Path(in.Dir), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		settings, _ := instsettings.Load(in.Dir, func(string) string { return "" })
		enabled := kernel == "on"
		want := StockModules{Profile: enabled, Digitalis: kernel != "off", Linker: enabled}
		if got := SelectStockModules(in, settings); got != want || got.Any() != want.Any() {
			t.Errorf("next_kernelsu=%q: got %+v, want %+v", kernel, got, want)
		}
	}
}

func TestOpenGLSelection(t *testing.T) {
	for _, tc := range []struct {
		toml, ini, gpu  string
		opengl, profile bool
	}{
		{"", "", "host", false, false},
		{"", "opengl", "host", true, false},
		{"[guest]\nnext_kernelsu = 'on'\n", "opengl", "host", true, true},
		{"[guest]\nnext_kernelsu = 'off'\n", "opengl", "host", false, false},
		{"[emulator]\nnext_graphics_backend = 'opengl'\n", "", "host", true, false},
		{"[emulator]\nnext_graphics_backend = 'vulkan'\n", "opengl", "host", false, false},
		{"[emulator]\nnext_render_mode = 'software'\n", "opengl", "host", false, false},
		{"[emulator]\nnext_render_mode = 'hardware'\n", "opengl", "software", true, false},
		{"[broken\n", "opengl", "host", false, false},
	} {
		in := stockPlayInstance(t)
		in.Config.Set("hw.gpu.mode", tc.gpu)
		in.Config.Set("modavd.graphicsBackend", tc.ini)
		in.Config.Set("modavd.soc_model", "Custom CPU")
		if err := os.WriteFile(instsettings.Path(in.Dir), []byte(tc.toml), 0600); err != nil {
			t.Fatal(err)
		}
		settings, _ := instsettings.Load(in.Dir, nil)
		if m := SelectStockModules(in, settings); m.OpenGL != tc.opengl || m.Profile != tc.profile {
			t.Errorf("%+v: %+v", tc, m)
		}
		// A GPU name alone needs no module under OpenGL: it would not be applied.
		in.Config.Set("modavd.soc_model", "")
		in.Config.Set("modavd.gl_renderer", "Custom GPU")
		if m := SelectStockModules(in, settings); m.OpenGL && m.Profile {
			t.Errorf("%+v: the GPU name selects a module", tc)
		}
	}
}

// TestAutomaticTranslatorKeepsOpenGLErrors: only a boot that needs KernelSU for the translator alone goes on without it.
func TestAutomaticTranslatorKeepsOpenGLErrors(t *testing.T) {
	in := stockPlayInstance(t)
	in.Config.Set("hw.gpu.mode", "host")
	r, _, d := playTestComponent(t)
	writeTranslatorManifest(t, r, d.Digest)
	s := Service{Root: r}
	if m, _, err := s.PlanStockModules(in, instsettings.Defaults()); err != nil || m.Any() {
		t.Fatalf("%+v %v", m, err)
	}
	in.Config.Set("modavd.graphicsBackend", "opengl")
	if _, _, err := s.PlanStockModules(in, instsettings.Defaults()); err == nil {
		t.Fatal("hid the KernelSU error of a chosen backend")
	}
}

func TestStockProfileRestartPortHandoff(t *testing.T) {
	for _, reason := range []string{"linux-device-profile", "linux-digitalis", "linux-digitalis-fallback", "linux-linker-alias"} {
		if !IsStockRestart(reason) {
			t.Fatalf("missing port handoff for %q", reason)
		}
	}
	if IsStockRestart("") || IsStockRestart("execution-bridge-restart") {
		t.Fatal("unexpected port handoff for an unrelated boot")
	}
	calls := 0
	probe := func(ports []int) ([]int, error) {
		if !slices.Equal(ports, []int{23010, 23011, 23012}) {
			t.Fatalf("wrong ports %v", ports)
		}
		calls++
		if calls == 1 {
			return ports[:1], nil
		}
		return nil, nil
	}
	if err := WaitStockRestartPorts(t.Context(), 23010, probe); err != nil || calls != 2 {
		t.Fatalf("calls=%d error=%v", calls, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := WaitStockRestartPorts(ctx, 23010, probe); err == nil || calls != 2 {
		t.Fatalf("cancellation ignored, calls=%d error=%v", calls, err)
	}
}
