package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/i18n"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// TestHelpFollowsCapabilities checks the list of every platform row on any computer. The words that the command table
// chooses for the running host are not looked at.
func TestHelpFollowsCapabilities(t *testing.T) {
	windowsOnly := []string{"regional", "proxy", "game-sources", "game-apps", "game-files", "import-game", "forget-storage",
		"export", "import", "bridge", "ksu", "app-root", "gles32"}
	unix := func(more ...string) []string { return append(slices.Clone(windowsOnly), more...) }
	const (
		create     = "data-encryption language timezone"
		set        = "data-gb language timezone diagnostics app-keepalive smart-memory-optimization next-installer frame-generation frame-multiplier super-resolution boss-key"
		mac        = " next-translator graphics-backend show-window-fps device-profile soc-manufacturer soc-model gl-vendor gl-renderer"
		classic    = "play-store kernelsu lkm-sha256 frame-generation"
		fetch      = " accept-license keep-downloads mirror mirror-url connect-timeout stall-timeout manifest-timeout test-free-space-mb"
		vendorFile = "source-install source-index source-file source-hash"
		install    = "source cdk-dpapi automas-version package sha256 after-pid reopen reopen-arg handoff-id"
	)
	for _, tc := range []struct {
		name     string
		platform root.Platform
		games    bool
		native   bool // a macOS build with cgo, whatever this computer is
		display  string
		hidden   []string
		options  map[string]string // the hidden ones of the commands that stay
	}{
		{"windows", root.WindowsPlatform(), false, false, "", nil, map[string]string{"start": "wait", "set": "graphics-backend"}},
		{"linux desktop", root.LinuxPlatform(), true, false, ":1", unix("report-config", "collect-info"),
			map[string]string{"create": create, "set": set, "start": "no-bridge", "components": classic + fetch, "disk": "yes", "keymap": vendorFile, "update": install}},
		{"linux without a display", root.LinuxPlatform(), false, false, "", unix("report-config", "collect-info", "window"),
			map[string]string{"create": create, "set": set, "start": "window no-bridge wait", "components": classic + fetch, "disk": "yes", "keymap": vendorFile, "update": install}},
		{"macos with a window", root.DarwinPlatform(), true, true, "", unix("device-options"),
			map[string]string{"create": create, "set": set + mac, "start": "no-bridge", "stop": "force", "components": classic, "disk": "yes", "keymap": vendorFile}},
		{"macos without cgo", root.DarwinPlatform(), false, false, "", unix("device-options", "update", "report-config", "collect-info", "window"),
			map[string]string{"create": create, "set": set + mac, "start": "window no-bridge wait", "stop": "force", "components": classic + fetch, "disk": "yes", "keymap": vendorFile}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DISPLAY", tc.display)
			h := hostCapsOf(tc.platform, func() bool { return tc.games })
			if tc.platform.AppleSilicon() {
				c := &h.info.Capabilities
				c.Reports, c.ComponentsFetch, c.Update = tc.native, tc.native, tc.native
				h.next.WindowShow, h.next.WindowDetach = tc.native, tc.native
			}
			// The Linux problem report comes and goes with its own declaration.
			if h.info.Capabilities.Reports && tc.platform.Linux() {
				tc.hidden = slices.DeleteFunc(tc.hidden, func(s string) bool { return s == "report-config" || s == "collect-info" })
			}
			for _, c := range commands {
				if got, want := c.listed(h), !slices.Contains(tc.hidden, c.name) && c.name != "play"; got != want {
					t.Errorf("%s: listed %v, want %v", c.name, got, want)
				}
				if !c.listed(h) {
					continue
				}
				e, hidden := commandHelp(c, h), strings.Fields(tc.options[c.name])
				for _, f := range c.flags {
					shown := slices.ContainsFunc(e.Options, func(o HelpOption) bool { return o.Flag == "--"+f.name || strings.HasPrefix(o.Flag, "--"+f.name+" ") })
					if shown == slices.Contains(hidden, f.name) {
						t.Errorf("%s --%s: shown %v", c.name, f.name, shown)
					}
					if !shown && strings.Contains(e.Usage, "[--"+f.name) {
						t.Errorf("%s --%s is still in the usage: %s", c.name, f.name, e.Usage)
					}
				}
				if strings.Contains(e.Usage, "[]") || strings.Count(e.Usage, "[") != strings.Count(e.Usage, "]") {
					t.Errorf("%s: usage %q", c.name, e.Usage)
				}
			}
			for _, name := range tc.hidden {
				if e := commandHelp(findCommand(name), h); !strings.Contains(e.Details, "当前平台不支持此命令") || len(e.Options) != 0 {
					t.Errorf("help %s: %+v", name, e)
				}
			}
		})
	}
}

func TestHelpWordsForPartOfACommand(t *testing.T) {
	t.Setenv("DISPLAY", ":1")
	linux := hostCapsOf(root.LinuxPlatform(), func() bool { return true })
	t.Setenv("DISPLAY", "")
	remote := hostCapsOf(root.LinuxPlatform(), func() bool { return false })
	mac := hostCapsOf(root.DarwinPlatform(), func() bool { return false })
	bound := hostCapsOf(root.DarwinPlatform(), func() bool { return true })
	mac.next.WindowShow, bound.next.WindowShow = true, true // a build with cgo, whatever this computer is
	for _, tc := range []struct {
		host      string
		caps      hostCaps
		cmd       string
		want, not []string
	}{
		{"linux", linux, "start", []string{"[--window | --headless]", "[--wait]", "launch_failed", "data.game.end"}, []string{"执行桥", "经典引擎"}},
		{"linux without a display", remote, "start", []string{" [--headless] "}, []string{"--window", "--wait"}},
		{"linux", linux, "window", []string{"detach"}, []string{"隐藏", "老板键"}},
		{"linux", linux, "disk", []string{"modavd disk <i> info|share|shared|verify-shared|detach"}, []string{"trim", "compact", "reclaim", "--yes"}},
		{"macos", mac, "disk", []string{"modavd disk <i> info|share|shared|verify-shared|detach"}, []string{"trim", "compact", "reclaim", "--yes"}},
		{"linux", linux, "playstore", []string{"modavd playstore <i> status", "built-in"}, []string{"install", "gsfid"}},
		{"linux", linux, "components", []string{"[status [--engine next]]", root.LinuxSDKAdvice}, []string{"fetch", "import", "KernelSU"}},
		{"linux", linux, "set", []string{"--next-translator", "--device-profile", "--graphics-backend", "--show-window-fps"}, []string{"老板键", "诊断", "补帧"}},
		{"linux", linux, "keymap", []string{"preview-import"}, []string{"sources", "--source-"}},
		{"linux", linux, "update", []string{"[status|check]", "--channel", "modavd-gui"}, []string{"install", "Mirror", "Windows", "托盘"}},
		{"macos", mac, "update", []string{"status|check|prepare|install|recover", "--package"}, nil},
		{"macos", mac, "start", []string{" [--headless] ", "仅支持无头启动"}, []string{"--window", "--wait"}},
		{"macos with a window", bound, "start", []string{"[--window | --headless]", "[--wait]", "data.game.end"}, nil},
		{"macos", mac, "window", []string{"需要先绑定"}, nil},
		{"macos with a window", bound, "window", []string{"show|hide|detach"}, nil},
		{"macos", mac, "stop", []string{"stop --all"}, []string{"--force"}},
	} {
		e := commandHelp(findCommand(tc.cmd), tc.caps)
		text := e.Usage + "\n" + e.Summary + "\n" + e.Details
		for _, s := range tc.want {
			if !strings.Contains(text, s) {
				t.Errorf("%s: help %s lacks %q: %s", tc.host, tc.cmd, s, text)
			}
		}
		for _, s := range tc.not {
			if strings.Contains(text, s) {
				t.Errorf("%s: help %s has %q: %s", tc.host, tc.cmd, s, text)
			}
		}
		if en := i18n.Translate(i18n.English, e.Details); i18n.HasHan(en) {
			t.Errorf("%s: help %s is not translated: %s", tc.host, tc.cmd, en)
		}
	}
}

func TestDropOption(t *testing.T) {
	const usage = "<i> [--window | --headless] [--timeout 300] [--no-bridge] [--data-gb auto|N] [--data 1] | stop --all [--force]"
	for name, want := range map[string]string{
		"window":    "<i> [--headless] [--timeout 300] [--no-bridge] [--data-gb auto|N] [--data 1] | stop --all [--force]",
		"no-bridge": "<i> [--window | --headless] [--timeout 300] [--data-gb auto|N] [--data 1] | stop --all [--force]",
		"data":      "<i> [--window | --headless] [--timeout 300] [--no-bridge] [--data-gb auto|N] | stop --all [--force]",
		"data-gb":   "<i> [--window | --headless] [--timeout 300] [--no-bridge] [--data 1] | stop --all [--force]",
		"force":     "<i> [--window | --headless] [--timeout 300] [--no-bridge] [--data-gb auto|N] [--data 1] | stop --all",
	} {
		if got := dropOption(usage, name); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// TestHiddenCommandsStillAnswer: help leaves a command out, but a caller that has it learns why it is refused, and the
// root stays as it was.
func TestHiddenCommandsStillAnswer(t *testing.T) {
	h := thisHost()
	dir := testutil.TempDir(t)
	t.Setenv("DISPLAY", "")
	for _, args := range [][]string{
		{"ksu", "1", "status"}, {"gles32", "1", "status"}, {"bridge", "1", "verify"}, {"forget-storage", "1", "--yes"},
		{"game-sources"}, {"report-config"}, {"collect-info"}, {"components", "fetch"}, {"components", "fetch", "--accept-license"},
	} {
		if args[0] == "components" && hasFetch(h) || args[0] != "components" && findCommand(args[0]).listed(h) {
			continue // works here
		}
		var out, log bytes.Buffer
		code := run(t.Context(), append([]string{"--root", dir, "--json"}, args...), strings.NewReader(""), &out, &log, defaultDeps())
		var env struct{ Error struct{ Code string } }
		if err := json.Unmarshal(out.Bytes(), &env); err != nil || code != 4 || env.Error.Code != errs.Unsupported {
			t.Errorf("%v: exit %d, %s %s", args, code, out.String(), log.String())
		}
	}
	if left, err := filepath.Glob(filepath.Join(dir, "*")); err != nil || len(left) != 0 {
		t.Errorf("left in the root: %v %v", left, err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Error(err)
	}
}
