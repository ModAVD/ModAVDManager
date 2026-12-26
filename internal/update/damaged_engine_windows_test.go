//go:build windows

package update

import (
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
	if err := e33Stage(t, u, n, e33Payload(t, n, files, false, true, false), false, Version{0, n, 0}.String()); err != nil {
		t.Fatal(err)
	}
	if st, err := u.InstallHandoff(t.Context()); err != nil || st.CurrentVersion != (Version{0, n, 0}).String() {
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
			t.Run(damage.name+" "+Version{0, latest, 0}.String(), func(t *testing.T) {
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
				if same := strings.Contains(st.Message, "重新安装"); same != (latest == 37) {
					t.Errorf("message %q", st.Message)
				}
				st, err = u.Install(t.Context())
				if want := (Version{0, latest, 0}).String(); err != nil || !st.Updated || st.CurrentVersion != want {
					t.Fatalf("install: %+v %v", st, err)
				}
				if !r.EmulatorPresentFor(root.NextEngineName) || read(t, r, nextLauncherRel) != "fixture next launcher" {
					t.Fatal("the launcher was not put back")
				}
				if read(t, r, "avd/mas_6.avd/userdata-qemu.img") != "game data" {
					t.Fatal("instance data changed")
				}
				if st, err = u.Check(t.Context()); err != nil || st.UpdateAvailable {
					t.Fatalf("offered again after the repair: %+v %v", st, err)
				}
			})
		}
	}
}

// TestDamagedEngineGuards: a repair never goes back to an older version, and an engine of another build, or a
// minimum above the installed package, is refused as before.
func TestDamagedEngineGuards(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	t.Run("older release", func(t *testing.T) {
		r := nextOnlyRoot(t, 38).Root
		u := repairSource(t, 37).updater(r)
		if err := os.Remove(u.l.at(nextLauncherRel)); err != nil {
			t.Fatal(err)
		}
		if st, err := u.Check(t.Context()); err != nil || st.UpdateAvailable {
			t.Fatalf("check offers an older version: %+v %v", st, err)
		}
		if st, err := u.Install(t.Context()); err != nil || st.Updated || st.PreparedVersion != "" {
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
