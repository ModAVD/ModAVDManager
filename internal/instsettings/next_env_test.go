package instsettings

import (
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
)

func TestNextEnv(t *testing.T) {
	dir := t.TempDir()
	load := func(key, value string) (Settings, int) {
		_, name, _ := strings.Cut(key, ".")
		write(t, dir, "[emulator]\n"+name+" = \""+value+"\"\n")
		s, warnings := Load(dir, noEnv)
		return s, len(warnings)
	}
	for _, e := range nextEnv {
		pass := func(v string) []string {
			if v == "" || (e.key == KeyNextVRAMGuard && engine.Next.Runtime().Process != engine.WindowsNextProcess) {
				return nil
			}
			return []string{e.env + "=" + v}
		}
		for value, want := range map[string][]string{"auto": nil, "on": pass(e.on), "off": pass(e.off), "bad": nil} {
			s, warnings := load(e.key, value)
			got, other := s.NextEngineEnv(), s.NextWindowEnv()
			if e.window {
				got, other = other, got
			}
			if !slices.Equal(got, want) || other != nil || (warnings != 0) != (value == "bad") {
				t.Errorf("%s = %s: %v, other %v, %d warnings; want %v", e.key, value, got, other, warnings, want)
			}
		}
		if e.off == "" {
			t.Errorf("%s: off passes nothing", e.key)
		}
		_, name, _ := strings.Cut(e.key, ".")
		if strings.Contains(string(Template(engine.Classic)), name) {
			t.Errorf("%s in the template of a classic instance", name)
		}
	}
	if s := Defaults(); s.NextEngineEnv() != nil || s.NextWindowEnv() != nil {
		t.Error("defaults pass variables")
	}
}

func TestNextVRAMGuard(t *testing.T) {
	windows := engine.Next.Runtime().Process == engine.WindowsNextProcess
	if got := strings.Contains(string(Template(engine.Next)), "# next_vram_guard = \"auto\"   # auto | on | off\n"); got != windows {
		t.Errorf("next_vram_guard in Next template: %v, want %v", got, windows)
	}
	dir := t.TempDir()
	for value, flag := range map[string]string{"on": "1", "off": "0"} {
		write(t, dir, "[emulator]\nnext_vram_guard = \""+value+"\"\n")
		s, warnings := Load(dir, noEnv)
		var want []string
		if windows {
			want = []string{"ANDROID_EMU_VK_VRAM_GUARD=" + flag}
		}
		if got := s.NextEngineEnv(); len(warnings) != 0 || !slices.Equal(got, want) {
			t.Errorf("next_vram_guard = %s: %v, warnings %v, want %v", value, got, warnings, want)
		}
	}
}
