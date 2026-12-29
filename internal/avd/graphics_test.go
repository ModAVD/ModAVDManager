package avd

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

const playImage = "system-images/android-37.0/google_apis_playstore/x86_64/"

func tomlSettings(t *testing.T, text string) instsettings.Settings {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(instsettings.Path(dir), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := instsettings.Load(dir, nil)
	return s
}

func TestGPUMode(t *testing.T) {
	for _, tc := range []struct {
		name, toml, ini string
		kind            engine.Kind
		want            string
	}{
		{"nothing written", "", "host", engine.Next, "host"},
		{"auto follows config.ini", "next_render_mode = \"auto\"", "software", engine.Next, "software"},
		{"auto passes on what is there", "", "Auto", engine.Next, "Auto"},
		{"hardware", "next_render_mode = \"hardware\"", "software", engine.Next, "host"},
		{"software", "next_render_mode = \"software\"", "host", engine.Next, "software"},
		{"software without config.ini", "next_render_mode = \"software\"", "", engine.Next, "software"},
		{"unknown value", "next_render_mode = \"fast\"", "software", engine.Next, "software"},
		{"broken file", "next_render_mode = ", "host", engine.Next, "host"},
		{"classic", "next_render_mode = \"software\"", "host", engine.Classic, "host"},
	} {
		in := &Instance{Engine: tc.kind, Config: NewIni()}
		in.Config.Set("hw.gpu.mode", tc.ini)
		if got := in.GPUMode(tomlSettings(t, "[emulator]\n"+tc.toml+"\n")); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestGraphicsBackend(t *testing.T) {
	const linux = engine.LinuxNextProcess
	for _, tc := range []struct {
		name              string
		process           engine.ProcessModel
		image, gpu        string
		toml, ini         string
		effective, choice string
	}{
		{"default", linux, playImage, "host", "", "", "vulkan", ""},
		{"0.61 opengl", linux, playImage, "host", "", "opengl", "opengl", "opengl"},
		{"0.61 vulkan", linux, playImage, "host", "", "vulkan", "vulkan", "vulkan"},
		{"0.61 unknown", linux, playImage, "host", "", "opengl -feature x", "vulkan", ""},
		{"auto leaves it to config.ini", linux, playImage, "host", "auto", "opengl", "opengl", "opengl"},
		{"modavd.toml first", linux, playImage, "host", "vulkan", "opengl", "vulkan", "vulkan"},
		{"modavd.toml opengl", linux, playImage, "host", "opengl", "", "opengl", "opengl"},
		{"unknown value", linux, playImage, "host", "metal", "opengl", "opengl", "opengl"},
		{"software rendering", linux, playImage, "software", "opengl", "opengl", "", ""},
		{"no Play image", linux, "system-images/android-37.0/google_apis/x86_64/", "host", "opengl", "", "", ""},
		{"windows", engine.WindowsNextProcess, playImage, "host", "opengl", "opengl", "", ""},
		{"macos", engine.DarwinNextProcess, playImage, "host", "opengl", "", "", ""},
	} {
		in := &Instance{Engine: engine.Next, Config: NewIni()}
		in.Config.Set("image.sysdir.1", tc.image)
		in.Config.Set("hw.gpu.mode", tc.gpu)
		if tc.ini != "" {
			in.Config.Set("modavd.graphicsBackend", tc.ini)
		}
		text := ""
		if tc.toml != "" {
			text = "[emulator]\nnext_graphics_backend = \"" + tc.toml + "\"\n"
		}
		s := tomlSettings(t, text)
		if got, choice := in.graphicsBackend(tc.process, s), in.graphicsChoice(tc.process, s); got != tc.effective || choice != tc.choice {
			t.Errorf("%s: %q, chosen %q, want %q, %q", tc.name, got, choice, tc.effective, tc.choice)
		}
		if tc.image == playImage && tc.gpu == "host" && (tc.effective != "") != slices.Contains(engine.GraphicsBackends(tc.process), engine.GraphicsOpenGL) {
			t.Errorf("%s: the choice is not where engine_caps declares it", tc.name)
		}
	}
}

// TestBootGraphics: a boot without KernelSU leaves a chosen OpenGL out. Vulkan needs none.
func TestBootGraphics(t *testing.T) {
	for _, tc := range []struct{ toml, want, vulkan string }{
		{"", "opengl", "vulkan"},
		{"[guest]\nnext_kernelsu = \"on\"\n", "opengl", "vulkan"},
		{"[guest]\nnext_kernelsu = \"off\"\n", "", "vulkan"},
		{"[guest]\nnext_kernelsu = \"maybe\"\n", "", "vulkan"},
		{"[broken\n", "", "vulkan"},
	} {
		in := &Instance{Engine: engine.Next, Config: NewIni()}
		in.Config.Set("image.sysdir.1", playImage)
		in.Config.Set("hw.gpu.mode", "host")
		s := tomlSettings(t, tc.toml)
		for _, choice := range [][2]string{{"opengl", tc.want}, {"vulkan", tc.vulkan}, {"", ""}} {
			in.Config.Set("modavd.graphicsBackend", choice[0])
			if got := in.bootGraphics(engine.LinuxNextProcess, s); got != choice[1] {
				t.Errorf("%q with %q: %q, want %q", choice[0], tc.toml, got, choice[1])
			}
			if got := in.bootGraphics(engine.WindowsNextProcess, s); got != "" {
				t.Errorf("windows: %q", got)
			}
		}
	}
}

func TestDeviceNamesPreferModavdTOML(t *testing.T) {
	in := &Instance{Config: NewIni()}
	in.Config.Set("modavd.soc_model", "Old")
	in.Config.Set("modavd.gl_vendor", "Old vendor")
	n := in.DeviceNames(tomlSettings(t, "[guest]\nnext_soc_model = \"New\"\nnext_gl_vendor = \"auto\"\nnext_gl_renderer = \"bad;name\"\n"))
	if n.SoCManufacturer != nil || *n.SoCModel != "New" || *n.GLVendor != "Old vendor" || n.GLRenderer != nil {
		t.Fatalf("%+v", n)
	}
}

// updateTestInstance is a new-engine instance with what an earlier version wrote in its config.ini.
func updateTestInstance(t *testing.T) (update func(UpdateOptions) error, get func() (*Instance, instsettings.Settings), dir string) {
	t.Helper()
	if !DeviceNamesSupported(engine.Next.Runtime().Process) {
		t.Skip("the names cannot be set here")
	}
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	const i = 3
	if err := os.MkdirAll(Dir(r, i), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateInstanceMeta(i, map[string]*jsonord.Value{root.InstanceEngineKey: jsonord.NewString(string(engine.Next))}); err != nil {
		t.Fatal(err)
	}
	reg, cfg := NewIni(), NewIni()
	reg.Set("path", Dir(r, i))
	if err := WriteIni(IniPath(r, i), reg); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{{"image.sysdir.1", playImage}, {"hw.gpu.mode", "host"}, {"modavd.soc_model", "Old CPU"}, {"modavd.gl_renderer", "Old GPU"}, {"modavd.graphicsBackend", "opengl"}} {
		cfg.Set(kv[0], kv[1])
	}
	if err := WriteIni(ConfigPath(r, i), cfg); err != nil {
		t.Fatal(err)
	}
	return func(o UpdateOptions) error { _, err := Update(r, i, o); return err },
		func() (*Instance, instsettings.Settings) {
			in, err := Get(r, i)
			if err != nil {
				t.Fatal(err)
			}
			s, _ := instsettings.Load(in.Dir, nil)
			return in, s
		}, Dir(r, i)
}

// TestUpdateMovesNamesToModavdTOML: only what is changed moves; the rest of both files stays.
func TestUpdateMovesNamesToModavdTOML(t *testing.T) {
	update, get, dir := updateTestInstance(t)
	const mine = "# mine\r\n[guest]\r\nnext_kernelsu = \"on\" # keep\r\nunknown = 1\r\n"
	if err := os.WriteFile(instsettings.Path(dir), []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	cpu, gpu, none, vulkan := "SM8850", "Adreno (TM) 840", "", engine.GraphicsVulkan
	if err := update(UpdateOptions{DeviceNames: DeviceNames{SoCModel: &cpu}}); err != nil {
		t.Fatal(err)
	}
	in, s := get()
	n := in.DeviceNames(s)
	if s.NextSoCModel != cpu || *n.SoCModel != cpu || *n.GLRenderer != "Old GPU" || n.SoCManufacturer != nil {
		t.Fatalf("%+v", n)
	}
	if _, left := in.Config.Get("modavd.soc_model"); left || in.Config.Value("modavd.gl_renderer") != "Old GPU" || in.Config.Value("modavd.graphicsBackend") != "opengl" {
		t.Fatalf("config.ini: %v", in.Config.Keys())
	}
	want := strings.Replace(mine, "[guest]\r\n", "[guest]\r\nnext_soc_model = \"SM8850\"\r\n", 1)
	if data, err := os.ReadFile(instsettings.Path(dir)); err != nil || string(data) != want {
		t.Fatalf("modavd.toml: %v\n got %q\nwant %q", err, data, want)
	}
	// There and back between the backends: the names stay.
	opengl := engine.GraphicsOpenGL
	if err := update(UpdateOptions{DeviceNames: DeviceNames{GLRenderer: &gpu}, GraphicsBackend: &opengl}); err != nil {
		t.Fatal(err)
	}
	in, s = get()
	if boot := in.BootDeviceNames(s); (boot.GLRenderer == nil) != (in.GraphicsBackend(s) == opengl) || *boot.SoCModel != cpu {
		t.Fatalf("names of an OpenGL boot: %+v", boot)
	}
	if err := update(UpdateOptions{GraphicsBackend: &vulkan}); err != nil {
		t.Fatal(err)
	}
	in, s = get()
	if boot := in.BootDeviceNames(s); s.NextGraphicsBackend != vulkan || boot.GLRenderer == nil || *boot.GLRenderer != gpu || *boot.SoCModel != cpu {
		t.Fatalf("names after the round trip: %+v", boot)
	}
	// Clearing works for a name of either file.
	in.Config.Set("modavd.soc_manufacturer", "Old maker")
	if err := WriteIni(filepath.Join(dir, "config.ini"), in.Config); err != nil {
		t.Fatal(err)
	}
	if err := update(UpdateOptions{DeviceNames: DeviceNames{SoCManufacturer: &none, SoCModel: &none, GLRenderer: &none}}); err != nil {
		t.Fatal(err)
	}
	if in, s = get(); in.DeviceNames(s).HasValues() || slices.ContainsFunc(in.Config.Keys(), func(k string) bool { return strings.HasPrefix(k, "modavd.") }) {
		t.Fatalf("not cleared: %+v %v", in.DeviceNames(s), in.Config.Keys())
	}
}

// TestUpdateKeepsOldNamesWhenModavdTOMLFails: until the new place has the value, the old one keeps it.
func TestUpdateKeepsOldNamesWhenModavdTOMLFails(t *testing.T) {
	for name, spoil := range map[string]func(dir string) error{
		"not TOML":       func(dir string) error { return os.WriteFile(instsettings.Path(dir), []byte("[guest\n"), 0o600) },
		"cannot be read": func(dir string) error { return os.Mkdir(instsettings.Path(dir), 0o700) },
		"cannot be saved": func(dir string) error {
			return os.Mkdir(instsettings.Path(dir)+".modavd-"+strconv.Itoa(os.Getpid())+".tmp", 0o700)
		},
	} {
		t.Run(name, func(t *testing.T) {
			update, get, dir := updateTestInstance(t)
			if err := spoil(dir); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(filepath.Join(dir, "config.ini"))
			if err != nil {
				t.Fatal(err)
			}
			cpu, none, title, vulkan := "SM8850", "", "New title", engine.GraphicsVulkan
			if err := update(UpdateOptions{Title: &title, DeviceNames: DeviceNames{SoCModel: &cpu, GLRenderer: &none}, GraphicsBackend: &vulkan}); err == nil {
				t.Fatal("no error")
			}
			if after, err := os.ReadFile(filepath.Join(dir, "config.ini")); err != nil || string(after) != string(before) {
				t.Fatalf("config.ini changed: %v\n%s", err, after)
			}
			in, s := get()
			if n := in.DeviceNames(s); *n.SoCModel != "Old CPU" || *n.GLRenderer != "Old GPU" {
				t.Fatalf("%+v", n)
			}
		})
	}
}

// TestUpdateRejectedLeavesModavdTOML: another setting of the same request that is refused leaves both files alone.
func TestUpdateRejectedLeavesModavdTOML(t *testing.T) {
	update, get, dir := updateTestInstance(t)
	cpu, cores := "SM8850", 99
	if err := update(UpdateOptions{DeviceNames: DeviceNames{SoCModel: &cpu}, CPU: &cores}); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(instsettings.Path(dir)); !os.IsNotExist(err) {
		t.Fatalf("modavd.toml: %v", err)
	}
	if in, s := get(); *in.DeviceNames(s).SoCModel != "Old CPU" {
		t.Fatal("the old name is gone")
	}
}
