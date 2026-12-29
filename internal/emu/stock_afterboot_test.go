//go:build linux || (darwin && arm64 && cgo)

package emu

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/guesttune"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// The optional settings a Windows boot of the same image gets are written on Linux too. This root has no adb, so each
// step can only warn: the warnings show that all of them ran, and the boot must succeed all the same. The macOS guest
// is left as it comes.
func TestStockAfterBootSettings(t *testing.T) {
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	steps := []string{"NetworkWatchlistService", "adb_allowed_connection_time", "安装未知应用"}
	var ran []string
	m := bootTestManager(t)
	m.Log = logx.New(func(level logx.Level, msg string) {
		for _, step := range steps {
			if level == logx.Warn && strings.Contains(msg, step) {
				ran = append(ran, step)
			}
		}
	})
	if err := os.WriteFile(filepath.Join(m.Root.Dir, root.MetadataFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	const i = 1
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	inst := &avd.Instance{Index: i, Name: root.AvdName(i), Engine: engine.Next, Config: avd.NewIni()}
	if _, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupAdopted, "", time.Time{}, "", "", &progressor{}); err != nil {
		t.Fatal(err)
	}
	want := steps
	if runtime.GOOS != "linux" {
		want = nil
	}
	if !slices.Equal(ran, want) {
		t.Errorf("steps %q, want %q", ran, want)
	}
}

// The stock image has no root.
func TestStockAfterBootSettingsNeedNoRoot(t *testing.T) {
	for _, command := range []string{persistentSettingsCommand, nextADBAuthExpiryCommand, guesttune.AllowInstallSourcesScript} {
		if slices.Contains(strings.Fields(command), "su") {
			t.Errorf("uses root: %q", command)
		}
	}
}
