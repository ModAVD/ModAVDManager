//go:build darwin && arm64

package cli

import (
	"bytes"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestMacHeadlessHelp(t *testing.T) {
	t.Setenv("MODAVD_NEXT_DISPLAY", "")
	for _, tc := range []struct {
		cmd, must string
		hidden    []string
	}{
		{"start", "--headless", []string{"--window", "--no-bridge"}},
		{"stop", "--all", []string{"--force"}},
		{"components", "--engine next", []string{"classic|next", "只支持 Windows", "1.5 GB"}},
		{"create", "--engine next", []string{"宿主输入法", "--data-encryption", "--no-bridge"}},
	} {
		e := entryOf(findCommand(tc.cmd))
		if !strings.Contains(e.Usage, tc.must) {
			t.Errorf("missing %s in %q", tc.must, e.Usage)
		}
		for _, bad := range tc.hidden {
			if strings.Contains(e.Usage+e.Details, bad) {
				t.Errorf("%s advertises %s", tc.cmd, bad)
			}
			for _, o := range e.Options {
				if strings.Contains(o.Flag+o.Help, bad) {
					t.Errorf("%s advertises %s", tc.cmd, o.Flag)
				}
			}
		}
	}
}

func TestMacDisplayHelp(t *testing.T) {
	for _, bound := range []bool{false, true} {
		entry := HelpEntry{Name: "start", Options: []HelpOption{{Flag: "--window"}, {Flag: "--headless"}, {Flag: "--no-bridge"}}}
		macDisplayHelp(&entry, bound)
		has := func(flag string) bool {
			return slices.ContainsFunc(entry.Options, func(o HelpOption) bool { return o.Flag == flag })
		}
		if strings.Contains(entry.Usage, "--window") != bound || has("--window") != bound || has("--no-bridge") || !has("--headless") {
			t.Fatalf("start bound=%v", bound)
		}
		entry = HelpEntry{Name: "stop", Options: []HelpOption{{Flag: "--force"}}}
		macDisplayHelp(&entry, bound)
		if has("--force") || strings.Contains(entry.Usage, "--force") {
			t.Fatal("force enabled")
		}
		entry = HelpEntry{Name: "window"}
		macDisplayHelp(&entry, bound)
		if strings.Contains(entry.Usage, "detach") != bound {
			t.Fatal("detach capability")
		}
	}
}

func TestMacMissingDisplayStaysHeadless(t *testing.T) {
	for _, name := range []string{"", "missing/NextDisplay.app", "../NextDisplay.app", "/NextDisplay.app"} {
		t.Setenv("MODAVD_NEXT_DISPLAY", name)
		if entry := entryOf(findCommand("start")); strings.Contains(entry.Usage, "--window") {
			t.Fatal("unavailable window advertised")
		}
	}
}

func TestMacDisplayArguments(t *testing.T) {
	t.Setenv("MODAVD_NEXT_DISPLAY", "")
	for _, tc := range []struct{ action, want string }{
		{"", "show|hide"}, {"wrong", "show|hide"},
		{"show", "display_unavailable"}, {"hide", "display_unavailable"}, {"DETACH", "display_unavailable"},
	} {
		var out, diagnostics bytes.Buffer
		args := []string{"--root", t.TempDir(), "--json", "window", "0"}
		if tc.action != "" {
			args = append(args, tc.action)
		}
		code := run(t.Context(), args, strings.NewReader(""), &out, &diagnostics, defaultDeps())
		result := out.String()
		if code == 0 || !strings.Contains(result, tc.want) || strings.Contains(result, "detach") ||
			(tc.want == "display_unavailable" && !strings.Contains(result, "unsupported")) {
			t.Fatalf("%s: %d %s %s", tc.action, code, out.String(), diagnostics.String())
		}
	}
}

func TestMacHelpBindingScope(t *testing.T) {
	calls := 0
	display := sync.OnceValue(func() bool { calls++; return false })
	for _, name := range []string{"stop", "create", "components", "status", "list"} {
		commandHelp(findCommand(name), display)
	}
	if calls != 0 {
		t.Fatal("probed display on unrelated help")
	}
	for _, name := range []string{"start", "window", "play"} {
		commandHelp(findCommand(name), display)
	}
	if calls != 1 {
		t.Fatal("binding was not scoped to one help operation")
	}
}
