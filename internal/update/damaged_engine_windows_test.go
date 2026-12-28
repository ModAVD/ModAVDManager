//go:build windows

package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
)

const nextLauncherRel = emulatorPrefix + root.NextEngineDir + "/" + root.NextEngineLauncher

// nextOnlyRoot installs Next-only package 0.n.0 over a fresh root whose only instance runs the new engine.
func nextOnlyRoot(t *testing.T, n int) *Updater {
	t.Helper()
	u := e33Updater(t)
	nextInstance(t, u.Root, 6)
	files := e33Files(t, n, false, true)
	if err := e33Stage(t, u, n, e33Payload(t, n, files, false, true, false), false, releaseVersion(0, n, 0).String()); err != nil {
		t.Fatal(err)
	}
	if st, err := u.InstallHandoff(t.Context()); err != nil || st.CurrentVersion != releaseVersion(0, n, 0).String() {
		t.Fatalf("install 0.%d.0: %+v %v", n, st, err)
	}
	return u
}

// repairSource serves Next-only package 0.n.0 as GitHub's latest release, with a minimum the installed package meets.
func repairSource(t *testing.T, n int) *fakeSources {
	t.Helper()
	f := newSources(t, n, zipOf(t, n, e33Payload(t, n, e33Files(t, n, false, true), false, true, false), true))
	f.note = `<!-- modavd: {"next_only":true,"min_updater":"v0.36.0"} -->`
	return f
}

// TestUpdateRepairsDamagedEngine: an engine that lost files (an antivirus quarantined emulator.exe) does not block the
// update, which puts them back - from a newer package or from the same version again.
func TestUpdateRepairsDamagedEngine(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	for _, damage := range []struct {
		name string
		do   func(l layout) error
	}{
		{"launcher gone", func(l layout) error { return os.Remove(l.at(nextLauncherRel)) }},
		{"launcher of another version put back", func(l layout) error {
			return os.WriteFile(l.at(nextLauncherRel), []byte("another launcher"), 0o644)
		}},
		{"engine directory gone", func(l layout) error {
			return os.RemoveAll(filepath.Join(l.emulator(), root.NextEngineDir))
		}},
		{"sdk emulator gone", func(l layout) error { return os.RemoveAll(l.emulator()) }},
	} {
		for _, latest := range []int{37, 38} {
			t.Run(damage.name+" "+releaseVersion(0, latest, 0).String(), func(t *testing.T) {
				r := nextOnlyRoot(t, 37).Root
				u := repairSource(t, latest).updater(r)
				if err := damage.do(u.l); err != nil {
					t.Fatal(err)
				}
				if v, ok := LocalVersion(r); ok {
					t.Fatalf("a damaged engine passes as %v", v)
				}
				st, err := u.Check(t.Context())
				if err != nil || !st.Updatable || !st.UpdateAvailable || st.UpdaterUpgradeRequired {
					t.Fatalf("check: %+v %v", st, err)
				}
				if !st.EngineDamaged || !strings.Contains(st.Message, "可以补齐") {
					t.Errorf("message %q", st.Message)
				}
				st, err = u.Install(t.Context())
				if want := releaseVersion(0, latest, 0).String(); err != nil || !st.Updated || st.CurrentVersion != want {
					t.Fatalf("install: %+v %v", st, err)
				}
				if !r.EmulatorPresentFor(root.NextEngineName) || read(t, r, nextLauncherRel) != "fixture next launcher" {
					t.Fatal("the launcher was not put back")
				}
				if read(t, r, "avd/mas_6.avd/userdata-qemu.img") != "game data" {
					t.Fatal("instance data changed")
				}
				if st, err = u.Check(t.Context()); err != nil || st.EngineDamaged || st.UpdateAvailable {
					t.Fatalf("offered again after the repair: %+v %v", st, err)
				}
			})
		}
	}
}

// TestDamagedEngineGuards: a repair never goes back to an older version, a minimum above the installed package is
// refused as before, and an engine of another build does not count as a damaged one.
func TestDamagedEngineGuards(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	t.Run("older release", func(t *testing.T) {
		r := nextOnlyRoot(t, 38).Root
		u := repairSource(t, 37).updater(r)
		if err := os.Remove(u.l.at(nextLauncherRel)); err != nil {
			t.Fatal(err)
		}
		if st, err := u.Check(t.Context()); err != nil || !st.Checked || !st.EngineDamaged || st.UpdateAvailable ||
			st.Message != "引擎文件不完整，更新源上还没有可以补齐的版本" {
			t.Fatalf("check with only an older version: %+v %v", st, err)
		}
		if st, err := u.Install(t.Context()); errs.CodeOf(err) != errs.UpdateUnavailable || st.Updated || st.PreparedVersion != "" {
			t.Fatalf("install: %+v %v", st, err)
		}
	})
	t.Run("minimum above the installed package", func(t *testing.T) {
		r := nextOnlyRoot(t, 37).Root
		f := repairSource(t, 39)
		f.note = `<!-- modavd: {"next_only":true,"min_updater":"v0.38.0"} -->`
		u := f.updater(r)
		if err := os.Remove(u.l.at(nextLauncherRel)); err != nil {
			t.Fatal(err)
		}
		if st, err := u.Check(t.Context()); err != nil || !st.EngineDamaged || !st.UpdateAvailable || !st.UpdaterUpgradeRequired ||
			!strings.Contains(st.Message, "须先升级到 0.38.0") || st.Advice == "" {
			t.Fatalf("minimum lost on check: %+v %v", st, err)
		}
		if _, err := u.Install(t.Context()); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "0.38.0") {
			t.Fatalf("install: %v", err)
		}
	})
	t.Run("engine of another build", func(t *testing.T) {
		r := nextOnlyRoot(t, 37).Root
		marker := emulatorPrefix + root.NextEngineDir + "/" + root.EngineMarkerFile
		other := strings.Replace(read(t, r, marker), "0.37.0", "0.36.0", 1)
		if err := os.WriteFile(layout{root: r.Dir}.at(marker), []byte(other), 0o644); err != nil {
			t.Fatal(err)
		}
		if v, ok := damagedVersion(r); ok {
			t.Fatalf("another build passes as a damaged %v", v)
		}
		st, err := newSources(t, 38, []byte("fixture")).updater(r).Check(t.Context())
		if err != nil || st.CurrentVersion != "" || st.EngineDamaged || !st.UpdateAvailable || st.Message != "有新版本 0.38.0" {
			t.Fatalf("unknown version should be offered a normal update: %+v %v", st, err)
		}
	})
	t.Run("not a ModAVD root", func(t *testing.T) {
		dir := t.TempDir()
		u := &Updater{Root: &root.Root{Dir: dir}, l: layout{root: dir}}
		if err := os.WriteFile(u.l.at(manifestName), []byte(`{"schema":1,"version":"v0.37.0","files":{"tools/x":{}}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if why := u.notUpdatable(); why == "" {
			t.Fatal("a manifest without an emulator counted as ModAVD")
		}
	})
}

// damagedWithStage is Next-only 0.installed.0 without its launcher, with an earlier preparation of 0.staged.0.
func damagedWithStage(t *testing.T, installed, staged int) *root.Root {
	t.Helper()
	u := nextOnlyRoot(t, installed)
	payload := e33Payload(t, staged, e33Files(t, staged, false, true), false, true, false)
	if err := e33Stage(t, u, staged, payload, false, releaseVersion(0, staged, 0).String()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(u.l.at(nextLauncherRel)); err != nil {
		t.Fatal(err)
	}
	return u.Root
}

// TestDamagedEngineOldStage: an older version left prepared is dropped, never installed over a damaged newer one,
// whether the source is unreachable or has nothing newer either.
func TestDamagedEngineOldStage(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	for _, offline := range []bool{false, true} {
		for name, install := range map[string]func(*Updater, context.Context) (*Status, error){
			"install": (*Updater).Install, "handoff": (*Updater).InstallHandoff,
		} {
			t.Run(fmt.Sprintf("%s offline %v", name, offline), func(t *testing.T) {
				r := damagedWithStage(t, 38, 37)
				f := repairSource(t, 37)
				u := f.updater(r)
				if offline {
					f.srv.Close()
				}
				st, err := install(u, t.Context())
				if errs.CodeOf(err) != errs.UpdateUnavailable || st.Updated || st.PreparedVersion != "" {
					t.Fatalf("%+v %v", st, err)
				}
				if v, ok := damagedVersion(r); !ok || v != releaseVersion(0, 38, 0) {
					t.Fatalf("the installed package changed: %v %v", v, ok)
				}
			})
		}
	}
}

// TestDamagedEngineUsesStage: a prepared version that repairs the engine is installed without the source.
func TestDamagedEngineUsesStage(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	for _, staged := range []int{37, 38} {
		r := damagedWithStage(t, 37, staged)
		want := releaseVersion(0, staged, 0).String()
		f := repairSource(t, staged)
		u := f.updater(r)
		f.srv.Close()
		if st, err := u.PrepareHandoff(t.Context()); err != nil || st.PreparedVersion != want {
			t.Fatalf("prepare %s offline: %+v %v", want, st, err)
		}
		if st, err := u.InstallHandoff(t.Context()); err != nil || !st.Updated || st.CurrentVersion != want || st.Checked {
			t.Fatalf("install %s offline: %+v %v", want, st, err)
		}
	}
}

// TestDamagedEngineMirrorBehind: MirrorChyan still has an older version; the repair comes from GitHub.
func TestDamagedEngineMirrorBehind(t *testing.T) {
	for _, cdk := range []string{"", "cdk"} {
		t.Run("cdk "+cdk, func(t *testing.T) {
			withSettings(t, SourceMirrorChyan, cdk)
			r := nextOnlyRoot(t, 38).Root
			f := repairSource(t, 38)
			f.mirror = func(q map[string]string) (int, any) {
				data := map[string]any{"version_name": "v0.37.0", "release_note": ""}
				if q["cdk"] != "" { // only a CDK gets an address, and the size with it
					data["url"], data["filesize"] = f.srv.URL+"/dl/old.zip", 1
				}
				return 0, data
			}
			u := f.updater(r)
			if old, err := u.mirrorLatest(t.Context(), cdk, nil); err != nil || old.version != releaseVersion(0, 37, 0) {
				t.Fatalf("the mirror must answer with the older version: %+v %v", old, err)
			}
			if err := os.Remove(u.l.at(nextLauncherRel)); err != nil {
				t.Fatal(err)
			}
			st, err := u.Check(t.Context())
			if err != nil || !st.UpdateAvailable || st.LatestVersion != "v0.38.0" {
				t.Fatalf("check: %+v %v", st, err)
			}
			if st, err = u.Install(t.Context()); err != nil || !st.Updated || st.CurrentVersion != "v0.38.0" {
				t.Fatalf("install: %+v %v", st, err)
			}
		})
	}
}

// TestRetryAfterFailedRollback: neither the new version nor the old one could be renamed into place, which leaves no
// sdk\emulator. Updating again, as the error advises, recovers first and then installs.
func TestRetryAfterFailedRollback(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	for name, install := range map[string]func(*Updater, context.Context) (*Status, error){
		"install": (*Updater).Install, "handoff": (*Updater).InstallHandoff,
	} {
		t.Run(name, func(t *testing.T) {
			r := nextOnlyRoot(t, 37).Root
			u := repairSource(t, 38).updater(r)
			saved := swapSDKRename
			t.Cleanup(func() { swapSDKRename = saved })
			swapSDKRename = func(from, to string) error {
				if to == u.l.emulator() {
					return errors.New("held by another program")
				}
				return saved(from, to)
			}
			if st, err := install(u, t.Context()); err == nil || st.Updated || !strings.Contains(errs.As(err).Advice, "再次运行更新") {
				t.Fatalf("both renames failed: %+v %v", st, err)
			}
			if lexists(u.l.emulator()) {
				t.Fatal("sdk\\emulator is still there")
			}
			swapSDKRename = saved
			if st, err := install(u, t.Context()); err != nil || !st.Updated || st.CurrentVersion != "v0.38.0" || st.Phase != phaseIdle {
				t.Fatalf("updating again: %+v %v", st, err)
			}
			if read(t, r, "avd/mas_6.avd/userdata-qemu.img") != "game data" {
				t.Fatal("instance data changed")
			}
		})
	}
}
