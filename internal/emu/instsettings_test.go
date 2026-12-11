package emu

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
)

// A start's reading: the template when there is none (never over one that is there), a warning per line not used,
// one line naming what is not default; a broken file is the defaults and the start goes on.
func TestBootSettings(t *testing.T) {
	for _, env := range []string{envSyncIO, "MODAVD_QOS_BOOST", "MODAVD_DL_DISK", "MODAVD_RES_WATCH", instsettings.NDKFastSigsegvEnv, instsettings.NDKDirectChainEnv, "MODAVD_GFX_WD_PATCH", "MODAVD_NDK_TABLE_PATCH", "MODAVD_LAUNCH_PREFETCH", instsettings.IRQChipEnv} {
		t.Setenv(env, "")
	}
	dir := t.TempDir()
	c := &allLines{}
	m := &Manager{Log: logx.New(c.sink)}
	inst := &avd.Instance{Index: 4, Name: "mas_4", Dir: dir}

	s := m.bootSettings(inst)
	if b, err := os.ReadFile(instsettings.Path(dir)); err != nil || string(b) != string(instsettings.Template()) {
		t.Fatalf("template: %q, %v", b, err)
	}
	if !s.DownloadDisk || !s.SyncIO || s.WHPXKernelIRQChip != instsettings.IRQChipAuto ||
		!slices.Equal(s.NDKFastSigsegv, []string{"com.hypergryph.arknights", "com.hypergryph.arknights.bilibili"}) {
		t.Fatalf("defaults: %+v", s)
	}
	if msgs := strings.Join(c.lines, "\n"); !strings.Contains(msgs, "实例 4 补上了设置文件模板") || strings.Contains(msgs, "不是默认值") {
		t.Fatalf("log: %s", msgs)
	}

	c2 := &allLines{}
	m.Log = logx.New(c2.sink)
	text := "[emulator]\nwhpx_kernel_irqchip = \"off\"\n[guest]\ndownload_disk = false\nresource_watch = true\n"
	writeSettingsFile(t, dir, text)
	s = m.bootSettings(inst)
	if s.DownloadDisk || s.WHPXKernelIRQChip != instsettings.IRQChipOff || !s.ResourceWatch {
		t.Fatalf("got %+v", s)
	}
	if b, _ := os.ReadFile(instsettings.Path(dir)); string(b) != text {
		t.Fatalf("file replaced: %q", b)
	}
	logged := strings.Join(c2.lines, "\n")
	if !strings.Contains(logged, "实例 4 这次开机不是默认值的设置: emulator.whpx_kernel_irqchip = \"off\"（modavd.toml 第 2 行）；"+
		"guest.download_disk = false（modavd.toml 第 4 行）") || strings.Contains(logged, "补上了") {
		t.Errorf("log:\n%s", logged)
	}
	// resource_watch = true is its default: not listed, no warning
	if strings.Contains(logged, "resource_watch") || strings.Contains(logged, "实例 4 的设置: ") {
		t.Errorf("unexpected warnings:\n%s", logged)
	}
}

func TestBootSettingsBrokenFile(t *testing.T) {
	for _, env := range []string{envSyncIO, "MODAVD_QOS_BOOST", "MODAVD_DL_DISK", "MODAVD_RES_WATCH", instsettings.NDKFastSigsegvEnv, instsettings.NDKDirectChainEnv, "MODAVD_GFX_WD_PATCH", "MODAVD_NDK_TABLE_PATCH", "MODAVD_LAUNCH_PREFETCH", instsettings.IRQChipEnv} {
		t.Setenv(env, "")
	}
	dir := t.TempDir()
	c := &allLines{}
	m := &Manager{Log: logx.New(c.sink)}
	inst := &avd.Instance{Index: 2, Name: "mas_2", Dir: dir}
	writeSettingsFile(t, dir, "[guest]\ndownload_disk = false\nresource_watch = maybe\n")
	s := m.bootSettings(inst)
	if !s.DownloadDisk || !s.ResourceWatch {
		t.Fatalf("broken file not at the defaults: %+v", s)
	}
	logged := strings.Join(c.lines, "\n")
	if !strings.Contains(logged, "实例 2 的设置: modavd.toml 第 3 行写得不对") || !strings.Contains(logged, "这次整份按默认值") ||
		strings.Contains(logged, "maybe") {
		t.Errorf("log:\n%s", logged)
	}
	// a value that parses but is not allowed: that line only
	c = &allLines{}
	m.Log = logx.New(c.sink)
	writeSettingsFile(t, dir, "[guest]\ndownload_disk = false\nresource_watch = \"maybe\"\n")
	s = m.bootSettings(inst)
	if s.DownloadDisk || !s.ResourceWatch {
		t.Fatalf("got %+v", s)
	}
	if logged := strings.Join(c.lines, "\n"); !strings.Contains(logged,
		`实例 2 的设置: modavd.toml 第 3 行 guest.resource_watch 的值不认识（只能是 true / false），按默认值 true`) || strings.Contains(logged, "maybe") {
		t.Errorf("log:\n%s", logged)
	}
	// the folder is not there: no template, the defaults, a warning, no panic
	c = &allLines{}
	m.Log = logx.New(c.sink)
	s = m.bootSettings(&avd.Instance{Index: 2, Name: "mas_2", Dir: filepath.Join(dir, "gone")})
	if !s.DownloadDisk {
		t.Fatalf("got %+v", s)
	}
	if logged := strings.Join(c.lines, "\n"); !strings.Contains(logged, "没能写设置文件模板") {
		t.Errorf("log:\n%s", logged)
	}
}

// ANDROID_EMU_WHPX_KERNEL_IRQCHIP from modavd.toml reaches the emulator's environment; set in modavd's own environment
// it is inherited and the file's value is not added.
func TestInstanceSettingsEmulatorEnv(t *testing.T) {
	set := func(text string) instsettings.Settings {
		dir := t.TempDir()
		writeSettingsFile(t, dir, text)
		s, _ := instsettings.Load(dir, os.Getenv)
		return s
	}
	t.Setenv(instsettings.IRQChipEnv, "")
	if got := set("[emulator]\nwhpx_kernel_irqchip = \"on\"\n").EmulatorEnv(true); len(got) != 1 || got[0] != instsettings.IRQChipEnv+"=2" {
		t.Errorf("on: %q", got)
	}
	t.Setenv(instsettings.IRQChipEnv, "0")
	if got := set("[emulator]\nwhpx_kernel_irqchip = \"on\"\n").EmulatorEnv(true); got != nil {
		t.Errorf("variable set: %q", got)
	}
}

// allLines keeps every log line, info included.
type allLines struct{ lines []string }

func (a *allLines) sink(_ logx.Level, msg string) { a.lines = append(a.lines, msg) }

func writeSettingsFile(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(instsettings.Path(dir), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
