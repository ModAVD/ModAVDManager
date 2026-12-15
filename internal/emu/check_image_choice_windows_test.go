//go:build windows

package emu

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/engine"
	"modavd/internal/root"
)

// The real Check on roots with each system image on disk (ModAVD/ModAVD#576), where the new engine is usable and where
// it is not. Only Windows runs the new engine, so these need the real manager entry and live here.

// imageChoiceManager lays out a root with adb, the classic emulator and, when nextEngine, the new engine; the images
// are what the flags say. Both engines' acceleration probes are answered from the cache, so no program is started.
func imageChoiceManager(t *testing.T, classicImg, nextImg, nextEngine bool) *Manager {
	t.Helper()
	m, _ := opsTestManager(t)
	r := m.Root
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	p := root.CurrentPlatform()
	if nextEngine {
		writeNextEngine(t, r, spec)
	}
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), "platform-tools", p.ADB), "MZ")
	emuDir := filepath.Join(r.RuntimeSDK(), "emulator")
	writeTestFile(t, filepath.Join(emuDir, p.Emulator), "MZ")
	writeTestFile(t, filepath.Join(emuDir, "qemu", p.QemuDir, p.QEMU), "MZ")
	writeTestFile(t, filepath.Join(emuDir, "qemu", p.QemuDir, p.QEMUHeadless), root.SelfBuiltMark)
	writeTestFile(t, filepath.Join(emuDir, root.EngineProps), "Pkg.Revision=1.2.3\nPkg.BuildId=mas-99\n")
	image := func(dir string) {
		for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
			writeTestFile(t, filepath.Join(r.RuntimeSDK(), dir, f), "x")
		}
	}
	if classicImg {
		image(p.SystemImageDir)
	}
	if nextImg {
		image(spec.ImageSysdir)
	}
	pass := accelResult{OK: true, Detail: "WHPX(10.0.26200) is installed and usable."}
	key := strings.ToLower(r.Dir)
	accelCache.Lock()
	accelCache.m[key] = accelCacheEntry{at: time.Now(), res: pass}
	accelCache.m[key+"|"+root.NextEngineName] = accelCacheEntry{at: time.Now(), res: pass}
	accelCache.Unlock()
	t.Cleanup(func() {
		accelCache.Lock()
		delete(accelCache.m, key)
		delete(accelCache.m, key+"|"+root.NextEngineName)
		accelCache.Unlock()
	})
	saved := vulkanProbeArgv
	t.Cleanup(func() { vulkanProbeArgv = saved })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	vulkanProbeArgv = func() ([]string, error) { return []string{exe, "-test.run=^TestVulkanProbeHelperProcess$"}, nil }
	t.Setenv("MODAVD_TEST_VKPROBE_CHILD", "1")
	return m
}

type imageCheck struct {
	res    *CheckResult
	byID   map[string]CheckItem
	byKind map[string]EngineCheck
	raw    string
}

func runImageCheck(t *testing.T, m *Manager) imageCheck {
	t.Helper()
	res, err := m.Check(context.Background(), CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := imageCheck{res: res, byID: map[string]CheckItem{}, byKind: map[string]EngineCheck{}}
	for _, it := range res.Items {
		c.byID[it.ID] = it
	}
	for _, e := range res.EngineChecks {
		c.byKind[e.Kind] = e
	}
	b, _ := json.Marshal(res)
	c.raw = string(b)
	return c
}

// otherBlockers are blocking items that failed for reasons of the machine running the test (a full disk), which
// the verdicts below must not depend on.
func (c imageCheck) otherBlockers() bool {
	for _, it := range c.res.Items {
		if it.ID != "components" && it.Blocking && it.OK != nil && !*it.OK {
			return true
		}
	}
	return false
}

func (c imageCheck) wantReady(t *testing.T, want bool) {
	t.Helper()
	if c.otherBlockers() {
		t.Logf("a host item fails here, the verdict is judged on the components item only")
		return
	}
	if c.res.Ready != want {
		t.Errorf("ready = %v, want %v: %s", c.res.Ready, want, c.raw)
	}
}

func classicComponentList(m *Manager) []ComponentStatus {
	return ComponentStatuses(m.Root.Components())
}

// TestCheckImageChoiceNewEngineUsable: with the new engine in the package, either image meets the required check.
func TestCheckImageChoiceNewEngineUsable(t *testing.T) {
	classicName := root.SystemImageName
	t.Run("neither image: the check does not pass and the item says it is a choice", func(t *testing.T) {
		m := imageChoiceManager(t, false, false, true)
		c := runImageCheck(t, m)
		c.wantReady(t, false)
		it := c.byID["components"]
		if it.OK == nil || *it.OK || it.Reason != "这个目录里缺少："+root.SystemImageChoiceName || it.Advice != root.FetchComponentsChoiceAdvice {
			t.Errorf("components = %+v", it)
		}
		si := c.res.SystemImage
		if si == nil || !si.Choice || len(si.SatisfiedBy) != 0 || len(si.Images) != 2 || si.Images[0].Installed || si.Images[1].Installed {
			t.Errorf("system_image = %+v", si)
		}
		if !strings.Contains(c.raw, `"satisfied_by":[]`) {
			t.Errorf("satisfied_by is not an empty list: %s", c.raw)
		}
		for _, kind := range []string{"classic", "next"} {
			if e := c.byKind[kind]; e.Ready || !slices.Equal(e.Missing, []string{"system-image"}) {
				t.Errorf("%s gate = %+v", kind, e)
			}
		}
	})
	t.Run("Android 14 only: as it always was, no new field", func(t *testing.T) {
		m := imageChoiceManager(t, true, false, true)
		c := runImageCheck(t, m)
		c.wantReady(t, true)
		if c.res.SystemImage != nil || strings.Contains(c.raw, "system_image") {
			t.Errorf("a new field for a root with Android 14: %s", c.raw)
		}
		if want := componentsItem(m.Root.Components(), m.missingAdvice); !reflect.DeepEqual(c.byID["components"], want) {
			t.Errorf("components item = %+v, want %+v", c.byID["components"], want)
		}
		if !reflect.DeepEqual(c.res.Components, classicComponentList(m)) {
			t.Errorf("components list changed: %+v", c.res.Components)
		}
		if e := c.byKind["classic"]; !e.Ready || len(e.Missing) != 0 {
			t.Errorf("classic gate = %+v", e)
		}
		if e := c.byKind["next"]; e.Ready || !slices.Equal(e.Missing, []string{"system-image"}) {
			t.Errorf("next gate = %+v", e)
		}
	})
	t.Run("Android 17 only, adb and the emulator there: the check passes and Android 17 meets the image item", func(t *testing.T) {
		m := imageChoiceManager(t, false, true, true)
		c := runImageCheck(t, m)
		c.wantReady(t, true)
		it := c.byID["components"]
		if it.OK == nil || !*it.OK || it.Reason != root.PlatformToolsName+"、"+root.NextSystemImageName || it.Advice != "" {
			t.Errorf("components = %+v", it)
		}
		if em := c.byID["emulator"]; em.OK == nil || !*em.OK {
			t.Errorf("emulator = %+v", em)
		}
		si := c.res.SystemImage
		if si == nil || !si.Choice || !slices.Equal(si.SatisfiedBy, []string{"next"}) || si.Images[0].Installed || !si.Images[1].Installed {
			t.Errorf("system_image = %+v", si)
		}
		// the classic facts stay what they are on disk; each engine keeps its own gate
		if got := c.res.Components[2]; got.ID != "system-image" || got.Installed || got.Name != classicName {
			t.Errorf("components[2] = %+v", got)
		}
		if e := c.byKind["classic"]; e.Ready || !slices.Equal(e.Missing, []string{"system-image"}) {
			t.Errorf("classic gate = %+v", e)
		}
		if e := c.byKind["next"]; !e.Ready || len(e.Missing) != 0 {
			t.Errorf("next gate = %+v", e)
		}
	})
	t.Run("Android 17 only without adb: still not ready, adb is what is missing", func(t *testing.T) {
		m := imageChoiceManager(t, false, true, true)
		if err := os.Remove(m.Root.AdbExe()); err != nil {
			t.Fatal(err)
		}
		c := runImageCheck(t, m)
		it := c.byID["components"]
		if it.OK == nil || *it.OK || it.Reason != "这个目录里缺少："+root.PlatformToolsName {
			t.Errorf("components = %+v", it)
		}
		c.wantReady(t, false)
	})
	t.Run("both images: as with Android 14 alone, no new field", func(t *testing.T) {
		m := imageChoiceManager(t, true, true, true)
		c := runImageCheck(t, m)
		c.wantReady(t, true)
		if c.res.SystemImage != nil || strings.Contains(c.raw, "system_image") {
			t.Errorf("a new field for a root with Android 14: %s", c.raw)
		}
		if want := componentsItem(m.Root.Components(), m.missingAdvice); !reflect.DeepEqual(c.byID["components"], want) {
			t.Errorf("components item = %+v", c.byID["components"])
		}
		for _, kind := range []string{"classic", "next"} {
			if e := c.byKind[kind]; !e.Ready || len(e.Missing) != 0 {
				t.Errorf("%s gate = %+v", kind, e)
			}
		}
	})
}

// TestCheckImageChoiceNewEngineNotUsable: a root whose package has no new engine keeps the classic check, whatever
// image is on disk: only Android 14 counts, and nothing new is printed.
func TestCheckImageChoiceNewEngineNotUsable(t *testing.T) {
	for _, c := range []struct {
		name                string
		classicImg, nextImg bool
		ready               bool
	}{
		{"neither", false, false, false},
		{"Android 14 only", true, false, true},
		{"Android 17 only: does not count without the engine", false, true, false},
		{"both", true, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := imageChoiceManager(t, c.classicImg, c.nextImg, false)
			got := runImageCheck(t, m)
			got.wantReady(t, c.ready)
			if got.res.SystemImage != nil || strings.Contains(got.raw, "system_image") {
				t.Errorf("a new field without the new engine: %s", got.raw)
			}
			if want := componentsItem(m.Root.Components(), m.missingAdvice); !reflect.DeepEqual(got.byID["components"], want) {
				t.Errorf("components item = %+v, want %+v", got.byID["components"], want)
			}
		})
	}
}

// setAccelResults replaces the cached acceleration answers of the two engines of m's root (imageChoiceManager cleans up).
func setAccelResults(m *Manager, classic, next accelResult) {
	key := strings.ToLower(m.Root.Dir)
	accelCache.Lock()
	accelCache.m[key] = accelCacheEntry{at: time.Now(), res: classic}
	accelCache.m[key+"|"+root.NextEngineName] = accelCacheEntry{at: time.Now(), res: next}
	accelCache.Unlock()
}

var (
	accelPass = accelResult{OK: true, Detail: "WHPX(10.0.26200) is installed and usable."}
	accelFail = accelResult{OK: false, Detail: "WHPX is not installed"}
)

// TestCheckAccelerationFollowsTheImageThatMeetsIt: where Android 17 alone meets the image item, the root's "can boot" is
// the new engine's acceleration probe (its verdict and its reason), because that is the engine whose boot gate sends the
// person back to the same page. Where Android 14 meets it, the classic probe decides as it always did.
func TestCheckAccelerationFollowsTheImageThatMeetsIt(t *testing.T) {
	for _, c := range []struct {
		name                string
		classicImg, nextImg bool
		classic, next       accelResult
		ready               bool
		whose               string // which probe's result is the acceleration item: "classic" / "next"
	}{
		{"Android 17 only, classic probe passes, new engine's fails: not ready", false, true, accelPass, accelFail, false, "next"},
		{"Android 17 only, classic probe fails, new engine's passes: ready", false, true, accelFail, accelPass, true, "next"},
		{"Android 17 only, both pass: ready", false, true, accelPass, accelPass, true, "next"},
		{"Android 14 only, classic probe passes, new engine's fails: ready as before", true, false, accelPass, accelFail, true, "classic"},
		{"Android 14 only, classic probe fails, new engine's passes: not ready as before", true, false, accelFail, accelPass, false, "classic"},
		{"both images, classic probe fails: the classic one decides", true, true, accelFail, accelPass, false, "classic"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := imageChoiceManager(t, c.classicImg, c.nextImg, true)
			setAccelResults(m, c.classic, c.next)
			got := runImageCheck(t, m)
			acc := got.byID["acceleration"]
			want := c.classic
			if c.whose == "next" {
				want = c.next
			}
			if wantItem := accelItem(want, accelSummary(want.Detail)); !reflect.DeepEqual(acc, wantItem) {
				t.Errorf("acceleration = %+v, want %+v", acc, wantItem)
			}
			if got.res.Ready != c.ready {
				t.Errorf("ready = %v, want %v: %s", got.res.Ready, c.ready, got.raw)
			}
			// the new engine's own gate does not move: it always judges its own probe
			if e := got.byKind["next"]; e.Ready != (c.nextImg && c.next.OK) {
				t.Errorf("next gate = %+v", e)
			}
		})
	}
}

// TestCheckImageChoiceNeedsAUsableNewEngine: files that are all there are not a usable engine. With the marker not
// matching its files the check does not treat Android 17 as meeting the image item: no system_image field, the classic
// components item as before, not ready (the engine's boot gate fails on its emulator item, not on missing files).
func TestCheckImageChoiceNeedsAUsableNewEngine(t *testing.T) {
	m := imageChoiceManager(t, false, true, true)
	spec, _ := engine.For(engine.Next)
	launcher := filepath.Join(m.Root.RuntimeSDK(), "emulator", spec.Dir, spec.Launcher)
	writeTestFile(t, launcher, "MZ changed after the marker was written")
	got := runImageCheck(t, m)
	if got.res.Ready {
		t.Errorf("ready with an engine whose marker does not match: %s", got.raw)
	}
	if got.res.SystemImage != nil || strings.Contains(got.raw, "system_image") {
		t.Errorf("Android 17 counted without a usable engine: %s", got.raw)
	}
	if want := componentsItem(m.Root.Components(), m.missingAdvice); !reflect.DeepEqual(got.byID["components"], want) {
		t.Errorf("components item = %+v, want %+v", got.byID["components"], want)
	}
	if em := got.byKind["next"]; em.Ready || slices.Contains(em.Missing, "system-image") {
		t.Errorf("next gate = %+v: its files are all there, its emulator item is what fails", em)
	}
}

// TestCheckImageChoiceEveryEntryCounts: the check reads the disk, not the way the image came: Android 17 put there by
// a file copy (what any download entry ends in) is the same as one the component page fetched.
func TestCheckImageChoiceEveryEntryCounts(t *testing.T) {
	m := imageChoiceManager(t, false, false, true)
	before := runImageCheck(t, m)
	before.wantReady(t, false)
	spec, _ := engine.For(engine.Next)
	for _, f := range []string{"system.img", "vendor.img", "kernel-ranchu", "ramdisk.img"} {
		writeTestFile(t, filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir, f), "x")
	}
	after := runImageCheck(t, m)
	after.wantReady(t, true)
	if it := after.byID["components"]; it.OK == nil || !*it.OK {
		t.Errorf("components = %+v", it)
	}
}
