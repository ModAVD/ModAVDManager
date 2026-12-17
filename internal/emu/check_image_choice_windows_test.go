//go:build windows

package emu

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// The real Check on roots with each system image on disk. New instances are
// Android 17 only: the required rows are the new engine's, and the Android 14
// image is required only while a classic instance exists. Only Windows runs the
// new engine, so these need the real manager entry and live here.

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

// createClassic makes a classic instance (files only) in m's root.
func createClassic(t *testing.T, m *Manager) {
	t.Helper()
	if _, err := m.Create(context.Background(), CreateRequest{filesOnly: true}); err != nil {
		t.Fatal(err)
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

func imageRow(t *testing.T, c CheckResult, id string) (ComponentStatus, bool) {
	t.Helper()
	for _, x := range c.Components {
		if x.ID == id {
			return x, true
		}
	}
	return ComponentStatus{}, false
}

// TestCheckRequiresTheNewEnginesImage: with no instance at all, the required rows are the new engine's. The Android 14
// image is neither required nor listed, whether it is on disk or not.
func TestCheckRequiresTheNewEnginesImage(t *testing.T) {
	for _, c := range []struct {
		name                string
		classicImg, nextImg bool
		ready               bool
	}{
		{"neither image", false, false, false},
		{"Android 17 only", false, true, true},
		{"Android 14 only does not count", true, false, false},
		{"both", true, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := imageChoiceManager(t, c.classicImg, c.nextImg, true)
			got := runImageCheck(t, m)
			got.wantReady(t, c.ready)
			it := got.byID["components"]
			if c.nextImg {
				if it.OK == nil || !*it.OK {
					t.Errorf("components = %+v", it)
				}
			} else if it.OK == nil || *it.OK || !strings.Contains(it.Reason, root.NextSystemImageName) {
				t.Errorf("components = %+v, want the missing API 37 image", it)
			}
			if _, ok := imageRow(t, *got.res, "classic-system-image"); ok {
				t.Errorf("the classic image is a required row without a classic instance: %s", got.raw)
			}
			si := got.res.SystemImage
			if si == nil || si.Choice || len(si.Images) != 1 || si.Images[0].Kind != root.NextEngineName ||
				si.Images[0].Installed != c.nextImg {
				t.Errorf("system_image = %+v", si)
			}
		})
	}
}

// TestCheckClassicImageOnlyWithAClassicInstance: the Android 14 image is required (and named) only while a classic
// instance exists. Missing, it says it is no longer downloaded; nothing offers a fetch for it.
func TestCheckClassicImageOnlyWithAClassicInstance(t *testing.T) {
	t.Run("classic instance, image missing", func(t *testing.T) {
		m := imageChoiceManager(t, false, true, true)
		createClassic(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, false)
		row, ok := imageRow(t, *got.res, "classic-system-image")
		if !ok || row.Installed || row.Name != root.SystemImageName {
			t.Fatalf("classic image row = %+v, %v: %s", row, ok, got.raw)
		}
		it := got.byID["components"]
		if it.OK == nil || *it.OK {
			t.Errorf("components = %+v", it)
		}
		if it.Advice != root.ClassicImageMissing {
			t.Errorf("advice = %q, want %q", it.Advice, root.ClassicImageMissing)
		}
		if strings.Contains(it.Advice, "components fetch") || strings.Contains(it.Advice, "补全组件") {
			t.Errorf("the retired image still offers a download: %q", it.Advice)
		}
		si := got.res.SystemImage
		if si == nil || si.Choice || len(si.Images) != 2 ||
			si.Images[0].Kind != root.NextEngineName || !si.Images[0].Installed ||
			si.Images[1].Kind != root.ClassicEngineName || si.Images[1].Installed {
			t.Errorf("system_image = %+v", si)
		}
	})
	t.Run("classic instance, image there", func(t *testing.T) {
		m := imageChoiceManager(t, true, true, true)
		createClassic(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, true)
		if row, ok := imageRow(t, *got.res, "classic-system-image"); !ok || !row.Installed {
			t.Errorf("classic image row = %+v, %v", row, ok)
		}
	})
	t.Run("only a next instance: no classic row", func(t *testing.T) {
		m := imageChoiceManager(t, false, true, true)
		nextInstance(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, true)
		if _, ok := imageRow(t, *got.res, "classic-system-image"); ok {
			t.Errorf("the classic image is required with no classic instance: %s", got.raw)
		}
	})
}

// TestCheckClassicOnlyRootIsReady: Ready says whether the instances of the folder can start. A folder with only
// classic instances whose Android 14 image is there is ready without the Android 17 image; what a new instance lacks
// is a hint, not a blocker. A Next instance (or none yet) needs the Android 17 image.
func TestCheckClassicOnlyRootIsReady(t *testing.T) {
	t.Run("classic instance, only the Android 14 image", func(t *testing.T) {
		m := imageChoiceManager(t, true, false, true)
		createClassic(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, true)
		if it := got.byID["components"]; it.OK == nil || !*it.OK {
			t.Errorf("components = %+v", it)
		}
		hint, ok := got.byID["new-instance"]
		if !ok || hint.OK == nil || *hint.OK || hint.Blocking || !strings.Contains(hint.Reason, root.NextSystemImageName) ||
			!strings.Contains(hint.Advice, "components fetch --engine next") {
			t.Errorf("new-instance hint = %+v, %v", hint, ok)
		}
		if e := got.byKind[root.ClassicEngineName]; !e.Ready {
			t.Errorf("classic engine check = %+v", e)
		}
	})
	t.Run("classic instance, both images: no hint", func(t *testing.T) {
		m := imageChoiceManager(t, true, true, true)
		createClassic(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, true)
		if _, ok := got.byID["new-instance"]; ok {
			t.Errorf("a hint with the Android 17 image there: %s", got.raw)
		}
	})
	t.Run("mixed root: Next still needs its own image", func(t *testing.T) {
		m := imageChoiceManager(t, true, false, true)
		createClassic(t, m)
		nextInstance(t, m)
		got := runImageCheck(t, m)
		got.wantReady(t, true)
		if _, ok := got.byID["new-instance"]; ok {
			t.Errorf("the image is missing for an existing instance, not just for creation: %s", got.raw)
		}
		if !got.byKind[root.ClassicEngineName].Ready || got.byKind[root.NextEngineName].Ready {
			t.Errorf("only Classic can boot: %s", got.raw)
		}
	})
}

// TestCheckAccelerationIsTheNewEngines: the root check is about new Next instances now, so its acceleration item is
// the new engine's probe; the classic gate keeps its own.
func TestCheckAccelerationIsTheNewEngines(t *testing.T) {
	for _, c := range []struct {
		name          string
		classic, next accelResult
	}{
		{"new engine passes, classic fails", accelFail, accelPass},
		{"new engine fails, classic passes", accelPass, accelFail},
		{"both pass", accelPass, accelPass},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := imageChoiceManager(t, true, true, true)
			setAccelResults(m, c.classic, c.next)
			got := runImageCheck(t, m)
			want := accelItem(c.next, accelSummary(c.next.Detail))
			if acc := got.byID["acceleration"]; !reflect.DeepEqual(acc, want) {
				t.Errorf("acceleration = %+v, want %+v", acc, want)
			}
			if got.res.Ready != c.next.OK {
				t.Errorf("ready = %v, want %v: %s", got.res.Ready, c.next.OK, got.raw)
			}
			if e := got.byKind[root.ClassicEngineName]; e.Ready != c.classic.OK {
				t.Errorf("classic gate = %+v", e)
			}
		})
	}
}

// TestCheckBrokenNextMarkerStillListsItsRows: with the marker not matching its files the emulator item fails, but the
// component rows are still the new engine's: a broken engine does not bring the Android 14 choice back.
func TestCheckBrokenNextMarkerStillListsItsRows(t *testing.T) {
	m := imageChoiceManager(t, false, true, true)
	spec, _ := engine.For(engine.Next)
	launcher := filepath.Join(m.Root.RuntimeSDK(), "emulator", spec.Dir, spec.Launcher)
	writeTestFile(t, launcher, "MZ changed after the marker was written")
	got := runImageCheck(t, m)
	if got.res.Ready {
		t.Errorf("ready with an engine whose marker does not match: %s", got.raw)
	}
	si := got.res.SystemImage
	if si == nil || si.Choice || len(si.Images) != 1 || si.Images[0].Kind != root.NextEngineName {
		t.Errorf("system_image = %+v", si)
	}
	if em := got.byKind[root.NextEngineName]; em.Ready || len(em.Missing) != 0 {
		t.Errorf("next gate = %+v: its files are all there, its emulator item is what fails", em)
	}
}

// TestCheckEveryEntryCounts: the check reads the disk, not the way the image came: Android 17 put there by a file copy
// (what any download entry ends in) is the same as one the component page fetched.
func TestCheckEveryEntryCounts(t *testing.T) {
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

// Use the actual Check on a Classic-only folder. The Next probes stay
// visible as hints, without misleading the existing Classic boot gate or
// claiming that present components need to be fetched.
func TestCheckClassicOnlyScopesNextDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		brokenMarker, accelFail, noImage bool
	}{
		{name: "untrusted marker", brokenMarker: true},
		{name: "failed acceleration probe", accelFail: true},
		{name: "each of the three hints is distinct", brokenMarker: true, accelFail: true, noImage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := imageChoiceManager(t, true, !tc.noImage, true)
			createClassic(t, m)
			spec, _ := engine.For(engine.Next)
			if tc.brokenMarker {
				writeTestFile(t, filepath.Join(m.Root.EngineEmulatorDir(), spec.Launcher), "MZ marker no longer matches")
			}
			if tc.accelFail {
				setAccelResults(m, accelPass, accelFail)
			}
			got := runImageCheck(t, m)
			got.wantReady(t, true)
			if !got.byKind[root.ClassicEngineName].Ready || got.byKind[root.NextEngineName].Ready {
				t.Fatalf("independent engine verdicts: %s", got.raw)
			}
			for id, want := range map[string]bool{
				"emulator-next": tc.brokenMarker, "acceleration-next": tc.accelFail, "new-instance": tc.noImage,
			} {
				it, found := got.byID[id]
				if found != want || found && (it.OK == nil || *it.OK || it.Blocking || it.Reason == "" || it.Advice == "") {
					t.Errorf("%s = %+v (found %t), want nonblocking failure %t", id, it, found, want)
				}
			}
			if it := got.byID["acceleration-next"]; strings.Contains(it.Reason, "ModAVD 无法启动") {
				t.Errorf("Next warning wrongly says ModAVD cannot boot: %+v", it)
			}
		})
	}
}

// Either healthy engine keeps the mixed root usable, but does not make
// the other engine's own launcher and acceleration checks pass.
func TestCheckMixedRootChecksBothEngines(t *testing.T) {
	for _, tc := range []struct {
		name               string
		badBuild, badAccel engine.Kind
	}{
		{name: "both pass"},
		{name: "classic build fails", badBuild: engine.Classic},
		{name: "classic acceleration fails", badAccel: engine.Classic},
		{name: "Next build fails", badBuild: engine.Next},
		{name: "Next acceleration fails", badAccel: engine.Next},
		{name: "both independently fail", badBuild: engine.Classic, badAccel: engine.Next},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := imageChoiceManager(t, true, true, true)
			createClassic(t, m)
			nextInstance(t, m)
			spec, _ := engine.For(engine.Next)
			switch tc.badBuild {
			case engine.Classic:
				writeTestFile(t, m.Root.QemuHeadlessExe(), "MZ unmarked Classic")
			case engine.Next:
				writeTestFile(t, filepath.Join(m.Root.EngineEmulatorDir(), spec.Launcher), "MZ new launcher; old marker")
			}
			switch tc.badAccel {
			case engine.Classic:
				setAccelResults(m, accelFail, accelPass)
			case engine.Next:
				setAccelResults(m, accelPass, accelFail)
			}
			got := runImageCheck(t, m)
			classic := tc.badBuild != engine.Classic && tc.badAccel != engine.Classic
			next := tc.badBuild != engine.Next && tc.badAccel != engine.Next
			wantReady := classic || next
			for id, want := range map[string]bool{
				"emulator-classic":     tc.badBuild != engine.Classic,
				"acceleration-classic": tc.badAccel != engine.Classic,
				"emulator":             tc.badBuild != engine.Next,
				"acceleration":         tc.badAccel != engine.Next,
			} {
				it, ok := got.byID[id]
				blocking := want || !wantReady
				if !ok || it.OK == nil || *it.OK != want || it.Blocking != blocking {
					t.Errorf("%s = %+v, want ok=%t blocking=%t", id, it, want, blocking)
				}
			}
			if got.res.Ready != wantReady {
				t.Errorf("mixed root ready=%t, want %t: %s", got.res.Ready, wantReady, got.raw)
			}
			if _, failed := firstBlockingFailure(got.res.Items); failed == wantReady {
				t.Errorf("legacy blocking items contradict root readiness: %s", got.raw)
			}
			for _, k := range []engine.Kind{engine.Classic, engine.Next} {
				e := got.byKind[string(k)]
				want := tc.badBuild != k && tc.badAccel != k
				if e.Ready != want {
					t.Errorf("%s independent ready=%t, want %t: %s", k, e.Ready, want, got.raw)
				}
			}
		})
	}
}

// A missing engine-check executable is an incomplete package, not a
// failed hardware test. The component hint covers both absence cases.
func TestCheckClassicOnlyMissingNextProbeIsAComponentHint(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		nextImage, nextInstalled bool
	}{
		{name: "no Next package"},
		{name: "only the Next probe is missing", nextImage: true, nextInstalled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := imageChoiceManager(t, true, tc.nextImage, tc.nextInstalled)
			createClassic(t, m)
			if tc.nextInstalled {
				spec, _ := engine.For(engine.Next)
				if err := os.Remove(m.accelCheckExe(spec)); err != nil {
					t.Fatal(err)
				}
			}
			got := runImageCheck(t, m)
			if !got.res.Ready || !got.byKind[root.ClassicEngineName].Ready || got.byKind[root.NextEngineName].Ready {
				t.Fatalf("Classic should be usable but not Next: %s", got.raw)
			}
			hint, found := got.byID["new-instance"]
			if !found || hint.Blocking || hint.OK == nil || *hint.OK || !strings.Contains(hint.Reason, root.EmulatorName) ||
				!strings.Contains(hint.Advice, root.NextPackageAdvice) {
				t.Errorf("expected only the incomplete package component hint: %+v", hint)
			}
			if tc.nextImage && strings.Contains(hint.Advice, "components fetch") {
				t.Errorf("a missing probe requires the full package, not a component download: %+v", hint)
			}
			for _, id := range []string{"emulator-next", "acceleration-next"} {
				if _, found := got.byID[id]; found {
					t.Errorf("duplicate diagnostic %q for an incomplete package: %s", id, got.raw)
				}
			}
		})
	}
}

func TestCheckMixedComponentsMatchEngineGates(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		classicOK, nextOK, noSharedADB bool
	}{
		{name: "Classic image absent", nextOK: true},
		{name: "Next image absent", classicOK: true},
		{name: "both images absent"},
		{name: "both images but no shared platform tools", classicOK: true, nextOK: true, noSharedADB: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := imageChoiceManager(t, tc.classicOK, tc.nextOK, true)
			createClassic(t, m)
			nextInstance(t, m)
			if tc.noSharedADB {
				adb := filepath.Join(m.Root.RuntimeSDK(), "platform-tools", root.CurrentPlatform().ADB)
				if err := os.Remove(adb); err != nil {
					t.Fatal(err)
				}
			}
			got := runImageCheck(t, m)
			classic, next := tc.classicOK && !tc.noSharedADB, tc.nextOK && !tc.noSharedADB
			wantReady := classic || next
			if got.res.Ready != wantReady || got.byKind[root.ClassicEngineName].Ready != classic ||
				got.byKind[root.NextEngineName].Ready != next {
				t.Fatalf("mixed root ready=%t, want=%t, classic=%t and next=%t: %s", got.res.Ready, wantReady, classic, next, got.raw)
			}
			// The legacy aggregate components line remains visible, but
			// consumers of that line must not block a healthy engine.
			if it := got.byID["components"]; it.OK == nil || *it.OK || it.Blocking == wantReady {
				t.Errorf("combined components should fail with blocking=%t: %+v", !wantReady, it)
			}
		})
	}
}

func TestCheckUnknownEngineDoesNotAssumeMixedRoot(t *testing.T) {
	m := imageChoiceManager(t, false, true, true)
	inst, err := m.Create(t.Context(), CreateRequest{filesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Root.EditInstanceMeta(inst.Index, func(meta *jsonord.Obj) error {
		meta.Set("engine", jsonord.NewString("unknown-fixture"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	nextInstance(t, m)
	got := runImageCheck(t, m)
	if got.res.Ready || !got.byKind[root.NextEngineName].Ready {
		t.Fatalf("unknown registration does not imply a second supported engine: %s", got.raw)
	}
}
