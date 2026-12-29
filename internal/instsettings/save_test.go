package instsettings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
)

func TestSaveKeepsTheRestOfTheFile(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{"in its table", "\ufeff# top\r\n[emulator]\r\nhost_gpu = \"auto\"\r\nnext_graphics_backend = 'opengl' # why\r\n[guest]\r\nx = 1\r\n",
			"\ufeff# top\r\n[emulator]\r\nhost_gpu = \"auto\"\r\nnext_graphics_backend = \"vulkan\" # why\r\n[guest]\r\nnext_soc_model = \"A 1\"\r\nx = 1\r\n"},
		{"no table", "# only this\n", "# only this\n\n[emulator]\nnext_graphics_backend = \"vulkan\"\n\n[guest]\nnext_soc_model = \"A 1\"\n"},
		{"dotted", "emulator.sync_io = false\nguest.next_soc_model = \"B\"\n",
			"emulator.next_graphics_backend = \"vulkan\"\nemulator.sync_io = false\nguest.next_soc_model = \"A 1\"\n"},
		{"inline", "emulator = { next_graphics_backend = \"auto\" }\nguest = {}\n",
			"emulator = { next_graphics_backend = \"vulkan\" }\nguest = {next_soc_model = \"A 1\"}\n"},
	} {
		dir := t.TempDir()
		write(t, dir, tc.before)
		if err := Save(dir, engine.Next, [][2]string{{KeyNextGraphics, "vulkan"}, {KeyNextSoCModel, "A 1"}}); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if data, err := os.ReadFile(Path(dir)); err != nil || string(data) != tc.after {
			t.Errorf("%s: %v\n got %q\nwant %q", tc.name, err, data, tc.after)
		}
	}
}

func TestSaveWithoutAFileOrWithAWrongValue(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, engine.Next, [][2]string{{KeyNextSoCModel, "bad;name"}}); err == nil {
		t.Fatal("saved a name the guest does not take")
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Fatalf("left %v %v", left, err)
	}
	if err := Save(dir, engine.Next, [][2]string{{KeyNextSoCModel, "A 1"}, {KeyNextGLVendor, "auto"}}); err != nil {
		t.Fatal(err)
	}
	s, warnings := Load(dir, nil)
	if s.NextSoCModel != "A 1" || s.NextGLVendor != "" || s.Source(KeyNextGLVendor) != Auto || len(warnings) != 0 {
		t.Fatalf("%q %q %v", s.NextSoCModel, s.NextGLVendor, warnings)
	}
	if left, err := filepath.Glob(filepath.Join(dir, "*")); err != nil || len(left) != 1 {
		t.Fatalf("left %v %v", left, err)
	}
}

// TestDeviceNamesStayOutOfReports: a name is the person's own text. Neither the log line nor the summary has it.
func TestDeviceNamesStayOutOfReports(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[guest]\nnext_soc_model = \"Secret CPU\"\nnext_gl_vendor = \"Secret;GPU\"\n")
	s, warnings := Load(dir, nil)
	all := strings.Join(append(append(Summary(dir, engine.Next, nil), s.Fixed()...), warnings...), "\n")
	if strings.Contains(all, "Secret") || !strings.Contains(all, "guest.next_soc_model = 固定为 已隐藏的名称（modavd.toml 第 2 行）") ||
		!strings.Contains(all, "guest.next_gl_vendor 的值不认识") {
		t.Fatal(all)
	}
}

func TestGraphicsSwitchesInTheTemplate(t *testing.T) {
	process := engine.Next.Runtime().Process
	next, classic := string(Template(engine.Next)), string(Template(engine.Classic))
	for name, want := range map[string]bool{
		"# next_render_mode = \"auto\"   # auto | hardware | software\n":  len(engine.RenderModes(process)) > 1,
		"# next_graphics_backend = \"auto\"   # auto | vulkan | opengl\n": engine.GraphicsBackends(process) != nil,
		"# next_soc_model = \"auto\"\n":                                   process != engine.DarwinNextProcess,
	} {
		if strings.Contains(next, name) != want || strings.Contains(classic, name) {
			t.Errorf("%q: want %t in the new engine's template only", name, want)
		}
	}
}
