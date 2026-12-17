//go:build !windows

package emu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/logx"
	"modavd/internal/root"
)

// TestCheckKeepsTheSystemImageRowOffWindows: a host without the new engine keeps its whole component table. An
// empty folder (macOS cannot create instances, so it always is one) with adb installed and the system image missing
// is not ready, lists the image and says what to download; the Android 14 retirement is Windows only.
func TestCheckKeepsTheSystemImageRowOffWindows(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mas-avd.json"), []byte(`{"adbServerPort": 20391, "scriptAdbServerPort": 20392}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Skipf("no root here: %v", err)
	}
	m := New(r, logx.New((&logx.Collector{}).Sink()))
	p := root.CurrentPlatform()
	if err := os.MkdirAll(filepath.Join(r.RuntimeSDK(), "platform-tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.RuntimeSDK(), "platform-tools", p.ADB), []byte("adb"), 0o755); err != nil {
		t.Fatal(err)
	}
	key := strings.ToLower(r.Dir)
	accelCache.Lock()
	accelCache.m[key] = accelCacheEntry{at: time.Now(), res: accelResult{OK: true, Detail: "ok"}}
	accelCache.Unlock()
	t.Cleanup(func() {
		accelCache.Lock()
		delete(accelCache.m, key)
		accelCache.Unlock()
	})
	res, err := m.Check(context.Background(), CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var image *ComponentStatus
	for i := range res.Components {
		if res.Components[i].ID == "system-image" {
			image = &res.Components[i]
		}
	}
	if image == nil || image.Installed {
		t.Fatalf("the missing system image is not listed: %+v", res.Components)
	}
	var item CheckItem
	for _, it := range res.Items {
		if it.ID == "components" {
			item = it
		}
	}
	if item.OK == nil || *item.OK || !strings.Contains(item.Reason, root.SystemImageName) {
		t.Fatalf("components = %+v, want the missing image", item)
	}
	if res.Ready {
		t.Errorf("ready with the system image missing")
	}
	if strings.Contains(item.Advice, root.ClassicImageMissing) || item.Advice == "" {
		t.Errorf("advice = %q, want the host's own download advice", item.Advice)
	}
}
