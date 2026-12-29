//go:build linux || (darwin && arm64 && cgo)

package emu

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/guesttune"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// The optional settings a Windows boot of the same image gets are written on Linux too, without root and without
// failing the boot. The macOS guest is left as it comes.
func TestStockAfterBootSettings(t *testing.T) {
	saved := afterBootFindQemu
	afterBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return host.Process{}, false, nil }
	t.Cleanup(func() { afterBootFindQemu = saved })
	for _, code := range []int{0, 1} {
		m := bootTestManager(t)
		if err := os.WriteFile(filepath.Join(m.Root.Dir, root.MetadataFile), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		const i = 1
		if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var cmds []string
		m.ADB.Exec = func(_ context.Context, args []string, stdout, _ io.Writer) int {
			mu.Lock()
			defer mu.Unlock()
			cmds = append(cmds, args[len(args)-1])
			if code != 0 {
				io.WriteString(stdout, "refused\n")
			}
			return code
		}
		inst := &avd.Instance{Index: i, Name: root.AvdName(i), Engine: engine.Next, Config: avd.NewIni()}
		if _, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupAdopted, "", time.Time{}, "", "", &progressor{}); err != nil {
			t.Fatalf("exit code %d: %v", code, err)
		}
		var want []string
		if runtime.GOOS == "linux" {
			want = []string{persistentSettingsCommand, nextADBAuthExpiryCommand, guesttune.AllowInstallSourcesScript}
		}
		if !slices.Equal(cmds, want) {
			t.Errorf("exit code %d: guest commands %q, want %q", code, cmds, want)
		}
		if slices.ContainsFunc(cmds, func(c string) bool { return strings.HasPrefix(c, "su ") || strings.Contains(c, " su ") }) {
			t.Errorf("root used: %q", cmds)
		}
	}
}
