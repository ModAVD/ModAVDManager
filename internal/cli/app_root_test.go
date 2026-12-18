//go:build windows

package cli

import (
	"context"
	"strings"
	"testing"

	"modavd/internal/emu"
)

func (f *fakeManager) AppRoot(ctx context.Context, i int, action string) (*emu.AppRootStatus, error) {
	return &emu.AppRootStatus{Index: i, Setting: action, Enabled: action == "on"}, nil
}
func TestAppRootInfoAndStatus(t *testing.T) {
	h := newHarness()
	h.fake.info = func(i int) (*emu.InstanceInfo, error) {
		in := sampleInstance(i)
		installed := true
		in.NextAppRoot = &emu.AppRootStatus{Index: i, Setting: "on", Enabled: true, ManagerInstalled: &installed}
		return &in, nil
	}
	for _, cmd := range []string{"status", "info"} {
		if r := h.run(t, nil, cmd, "3"); r.code != 0 || !strings.Contains(r.stdout, "允许给应用 root：开") || !strings.Contains(r.stdout, "KernelSU 管理应用：已安装") {
			t.Fatal(r)
		}
		r := h.run(t, nil, "--json", cmd, "3")
		data := envelope(t, r.stdout)["data"].(map[string]any)
		a := data["next_app_root"].(map[string]any)
		if a["enabled"] != true || a["manager_installed"] != true {
			t.Fatal(data)
		}
	}
}

func TestAppRootCommand(t *testing.T) {
	h := newHarness()
	for _, action := range []string{"status", "on", "off", "auto"} {
		r := h.run(t, nil, "--json", "app-root", "3", action)
		data, _ := envelope(t, r.stdout)["data"].(map[string]any)
		if r.code != 0 || data["setting"] != action || data["enabled"] != (action == "on") {
			t.Fatal(r)
		}
	}
	if r := h.run(t, nil, "app-root", "3", "toggle"); r.code != 2 {
		t.Fatal(r)
	}
}

func TestAppRootInvalidSettingsShowPending(t *testing.T) {
	var b strings.Builder
	formatAppRoot(&b, &emu.AppRootStatus{Setting: "auto", SettingsInvalid: true, CleanupPending: true})
	if got := b.String(); !strings.Contains(got, "不能自动") || !strings.Contains(got, "待撤销") || strings.Contains(got, "root：关") {
		t.Fatalf("pending revocation looked off: %q", got)
	}
}
