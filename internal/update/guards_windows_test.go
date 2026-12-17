//go:build windows

package update

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/buildinfo"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// TestMinUpdaterGuard: a release whose machine line asks for a newer updater is refused before anything is
// downloaded; equal or older minimums change nothing.
func TestMinUpdaterGuard(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	for _, tc := range []struct {
		name   string
		note   string
		refuse bool
	}{
		{"newer than local", `<!-- modavd: {"min_updater":"v0.37.0"} -->`, true},
		{"equal to local", `<!-- modavd: {"min_updater":"v0.36.0"} -->`, false},
		{"older than local", `<!-- modavd: {"min_updater":"v0.35.0"} -->`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := writeRoot(t, 36, nil)
			f := newSources(t, 37, zipOf(t, 37, pkgFiles(37, nil), false))
			f.note = tc.note
			u := f.updater(r)
			st, err := u.Prepare(context.Background())
			if !tc.refuse {
				if err != nil || st.PreparedVersion != "v0.37.0" {
					t.Fatalf("prepare: %+v %v", st, err)
				}
				return
			}
			if errs.CodeOf(err) != errs.NotReady || !strings.Contains(errs.As(err).Message, "先升级到 0.37.0") {
				t.Fatalf("must refuse: %v", err)
			}
			for _, part := range []string{"https://github.com/ModAVD/ModAVD/releases/tag/v0.37.0", "下载 0.37.0 版整包",
				"关掉所有实例，退出管理器", "托盘", `先删掉根目录里的 sdk\emulator 文件夹（里面没有实例和数据）`, "解压到原根目录并覆盖同名文件", "没有实例和 mas-avd.json", "再打开管理器更新到最新版"} {
				if !strings.Contains(errs.As(err).Advice, part) {
					t.Errorf("missing %q in advice: %v", part, err)
				}
			}
			if st.PreparedVersion != "" || phaseOf(u.l.readState()) != phaseIdle {
				t.Fatalf("staged anyway: %+v", st)
			}
			if n := f.requests.Load(); n != 1 {
				t.Fatalf("downloaded before refusing (%d requests)", n)
			}
		})
	}
}

func TestMinUpdaterWithoutRootVersion(t *testing.T) {
	u := e33Updater(t)
	for _, name := range []string{manifestName, "sdk/emulator/source.properties"} {
		if err := os.Remove(u.l.at(name)); err != nil {
			t.Fatal(err)
		}
	}
	if v, ok := LocalVersion(u.Root); ok {
		t.Fatalf("unexpected root version %v", v)
	}
	saved := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = saved })
	for _, tc := range []struct {
		version string
		block   bool
	}{{"0.52.0", true}, {"0.53.0", false}, {"dev", true}} {
		buildinfo.Version = tc.version
		err := u.minUpdaterCheck(&release{minUpdater: "0.53.0"})
		if (tc.block && errs.CodeOf(err) != errs.NotReady) || (!tc.block && err != nil) {
			t.Errorf("build %q: %v", tc.version, err)
		}
	}
}

// writeRoot only supplies a data disk. Register the instance as the manager sees it.
func registerClassic(t *testing.T, r *root.Root) {
	t.Helper()
	if err := os.WriteFile(avd.IniPath(r, 6), []byte("path.rel=avd/mas_6.avd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(avd.ConfigPath(r, 6), []byte("avd.ini.displayname=My Games\nimage.sysdir.1=system-images/android-34/google_apis/x86_64\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestNextOnlyFlagGuard: the machine line's next_only refuses before the download when the root has a classic
// instance, and names it.
func TestNextOnlyFlagGuard(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	r := writeRoot(t, 36, nil)
	registerClassic(t, r)
	f := newSources(t, 37, zipOf(t, 37, pkgFiles(37, nil), false))
	f.note = `<!-- modavd: {"next_only":true} -->`
	u := f.updater(r)
	st, err := u.Prepare(context.Background())
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "只带新引擎") ||
		!strings.Contains(err.Error(), "编号 6 (My Games)") {
		t.Fatalf("must refuse: %v", err)
	}
	if st.PreparedVersion != "" || phaseOf(u.l.readState()) != phaseIdle {
		t.Fatalf("staged anyway: %+v", st)
	}
	if n := f.requests.Load(); n != 1 {
		t.Fatalf("downloaded before refusing (%d requests)", n)
	}
}

// TestNextOnlyPackageGuard: a package that carries only the Next engine is refused when the root still has a
// classic instance, even without the machine-line flag; no installed file changes. With no classic instance the
// same package installs.
func TestNextOnlyPackageGuard(t *testing.T) {
	for _, tc := range []struct {
		name, metadata string
		incremental    bool
	}{
		{"classic instance", `{"instances":{"6":{"engine":"classic"}}}`, false},
		{"missing entry", "{}", false},
		{"missing file", "", false},
		{"incremental missing entry", "{}", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := e33Updater(t)
			registerClassic(t, u.Root)
			path := u.Root.MetadataPath()
			if tc.metadata == "" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte(tc.metadata), 0o644); err != nil {
				t.Fatal(err)
			}
			files := e33Files(t, 37, false, true)
			payload := e33Payload(t, 37, files, false, true, tc.incremental)
			err := e33Stage(t, u, 37, payload, tc.incremental, "v0.37.0")
			if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "编号 6 (My Games)") {
				t.Fatalf("must refuse: %v", err)
			}
			if !isFile(u.Root.EmulatorExe()) || read(t, u.Root, "说明.txt") != "ModAVD 0.36.0\n" {
				t.Fatal("installed files changed")
			}
			if phaseOf(u.l.readState()) != phaseIdle {
				t.Fatalf("phase %s", phaseOf(u.l.readState()))
			}
		})
	}
	for _, name := range []string{"Next instance", "metadata only"} {
		t.Run(name, func(t *testing.T) {
			u := e33Updater(t)
			if name == "Next instance" {
				registerClassic(t, u.Root)
				nextInstance(t, u.Root, 6)
			} else if err := os.WriteFile(u.Root.MetadataPath(), []byte(`{"instances":{"6":{"engine":"classic"},"9":{}}}`), 0o644); err != nil {
				// A leftover entry without an instance on disk is not an instance the product knows.
				t.Fatal(err)
			}
			stageNextOnly(t, u)
			if st, err := u.InstallHandoff(context.Background()); err != nil || !st.Updated {
				t.Fatalf("install: %+v %v", st, err)
			}
		})
	}
}

func stageNextOnly(t *testing.T, u *Updater) {
	t.Helper()
	files := e33Files(t, 37, false, true)
	payload := e33Payload(t, 37, files, false, true, false)
	if err := e33Stage(t, u, 37, payload, false, "v0.37.0"); err != nil {
		t.Fatal(err)
	}
}

func TestNextOnlyRangeGuard(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	big := bigFiles(1, 10, 300<<10)
	r := writeRoot(t, 36, big)
	registerClassic(t, r)
	files := merged(e33Files(t, 37, false, true), big)
	payload := e33Payload(t, 37, files, false, true, false)
	f := newSources(t, 37, zipOf(t, 37, payload, true))
	log := &dlLog{}
	f.dl = log.serve(f.zip, nil)
	st, err := f.updater(r).Prepare(context.Background())
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "My Games") ||
		st.Phase != phaseIdle || log.fullGets() != 0 || len(log.ranges) == 0 {
		t.Fatalf("range stage: %v %+v requests=%v", err, st, log.ranges)
	}
}

func TestNextOnlyBrokenMetadata(t *testing.T) {
	u := e33Updater(t)
	if err := os.WriteFile(u.Root.MetadataPath(), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := u.nextOnlyCheck(true)
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "修好 mas-avd.json") ||
		strings.Contains(err.Error(), "删") || strings.Contains(u.notUpdatable(), "删") {
		t.Fatalf("must request repair even without registered instances: %v", err)
	}
}

func TestNextOnlyInstallGuard(t *testing.T) {
	u := e33Updater(t)
	stageNextOnly(t, u)
	// Creation finishes after the first occupancy scan, before lockForSwap
	// takes the locks. The old pre-swap check would have missed it.
	scans := 0
	u.scan = func(bool) ([]processUse, error) {
		scans++
		if scans == 1 {
			registerClassic(t, u.Root)
		}
		return nil, nil
	}
	st, err := u.InstallHandoff(context.Background())
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "编号 6 (My Games)") || st.Updated || scans < 2 {
		t.Fatalf("must refuse at install: %+v %v scans=%d", st, err, scans)
	}
	if !isFile(u.Root.EmulatorExe()) {
		t.Fatal("classic engine was replaced")
	}
	if err := u.l.checkStaged(u.l.readState()); err != nil {
		t.Fatalf("the verified stage must stay: %v", err)
	}
}

func TestNextOnlyManifestLostDuringSwapLock(t *testing.T) {
	u := e33Updater(t)
	stageNextOnly(t, u)
	registerClassic(t, u.Root)
	removed := false
	u.scan = func(bool) ([]processUse, error) {
		if !removed {
			if err := os.Remove(u.l.pkgAt(manifestName)); err != nil {
				t.Fatal(err)
			}
			removed = true
		}
		return nil, nil
	}
	st, err := u.InstallHandoff(context.Background())
	if !removed || errs.CodeOf(err) != errs.UpdateRejected || st.Updated || !isFile(u.Root.EmulatorExe()) {
		t.Fatalf("lost manifest must block swap: %+v %v", st, err)
	}
}

func TestNextOnlyInstallDuringCreation(t *testing.T) {
	u := e33Updater(t)
	stageNextOnly(t, u)
	lock, free, err := host.TryLock(filepath.Join(u.Root.AvdHome(), ".mas_6.create.lock"))
	if err != nil || !free {
		t.Fatalf("creation lock: %v %v", free, err)
	}
	defer lock.Unlock()
	st, err := u.InstallHandoff(context.Background())
	if errs.CodeOf(err) != errs.Busy || st.Updated || st.Phase != phaseStaged || !isFile(u.Root.EmulatorExe()) {
		t.Fatalf("creation must block swap: %+v %v", st, err)
	}
	assertStartLocks(t, u.Root, false)
}

// The manual steps the min_updater refusal gives: delete sdk\emulator, unpack the package over the root. The
// installed version must then be that package's. Unpacking over a stale source.properties would leave the old build
// id, which no longer fits the manifest, and the root would fall back to the old version.
func TestManualUpgradeRecognizedAfterDeletingEmulator(t *testing.T) {
	for _, deleteEmulator := range []bool{true, false} {
		t.Run(fmt.Sprintf("delete sdk emulator %v", deleteEmulator), func(t *testing.T) {
			u := e33Updater(t)
			r := u.Root
			userFiles := map[string]string{
				filepath.Join(r.AvdHome(), "mas_6.avd", "userdata.img"): "user disk",
				filepath.Join(r.Dir, "downloads", "game.apk"):           "user download",
			}
			for p, body := range userFiles {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			metadata := read(t, r, "mas-avd.json")
			if v, ok := LocalVersion(r); !ok || v != (Version{0, 36, 0}) {
				t.Fatalf("before: %v %v", v, ok)
			}
			if deleteEmulator {
				if err := os.RemoveAll(filepath.Join(r.Dir, "sdk", "emulator")); err != nil {
					t.Fatal(err)
				}
			}
			files := e33Files(t, 37, false, true)
			for rel, body := range e33Payload(t, 37, files, false, true, false) {
				p := filepath.Join(r.Dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			v, ok := LocalVersion(r)
			err := u.minUpdaterCheck(&release{minUpdater: "v0.37.0"})
			if deleteEmulator {
				if !ok || v != (Version{0, 37, 0}) || err != nil {
					t.Fatalf("installed version after the manual upgrade: %v %v, min_updater check: %v", v, ok, err)
				}
			} else if v == (Version{0, 37, 0}) || errs.CodeOf(err) != errs.NotReady {
				// This is why the step is in the advice.
				t.Fatalf("a stale sdk\\emulator was expected to keep the old version: %v %v, %v", v, ok, err)
			}
			for p, body := range userFiles {
				if got, err := os.ReadFile(p); err != nil || string(got) != body {
					t.Fatalf("user file %s: %q %v", p, got, err)
				}
			}
			if read(t, r, "mas-avd.json") != metadata {
				t.Fatal("mas-avd.json changed")
			}
		})
	}
}

// A release note that asks for a newer updater after the package was staged: the install refuses on the fresh
// check even though a staged copy is there.
func TestInstallRechecksMinUpdaterOfStagedVersion(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	f := newSources(t, 37, zipOf(t, 37, pkgFiles(37, nil), false))
	u := f.updater(writeRoot(t, 36, nil))
	if _, err := u.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.note = `<!-- modavd: {"min_updater":"v0.37.0"} -->`
	st, err := u.Install(context.Background())
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "先升级到 0.37.0") || st.Updated {
		t.Fatalf("must refuse: %+v %v", st, err)
	}
	if v, _ := LocalVersion(u.Root); v != (Version{0, 36, 0}) {
		t.Fatalf("installed anyway: %v", v)
	}
	if v, ok := u.l.stagedVersion(); !ok || v != (Version{0, 37, 0}) {
		t.Fatalf("the stage must stay: %v %v", v, ok)
	}
}

// The source cannot be asked: the staging conclusion stands, and the staged version installs.
func TestInstallWithoutReleaseNoteKeepsStagedVersion(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	f := newSources(t, 37, zipOf(t, 37, pkgFiles(37, nil), false))
	u := f.updater(writeRoot(t, 36, nil))
	if _, err := u.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	u.githubAPI = "http://127.0.0.1:1/unreachable"
	st, err := u.Install(context.Background())
	if err != nil || !st.Updated || st.CurrentVersion != "v0.37.0" {
		t.Fatalf("install: %+v %v", st, err)
	}
}

// The hand-off asks no source; it uses what the last check saw for exactly the staged version.
func TestInstallHandoffRechecksMinUpdaterFromLastCheck(t *testing.T) {
	for _, tc := range []struct {
		name   string
		latest int
		note   string
		refuse bool
	}{
		{"last check asks for a newer updater", 37, `<!-- modavd: {"min_updater":"v0.37.0"} -->`, true},
		{"last check is satisfied", 37, `<!-- modavd: {"min_updater":"v0.36.0"} -->`, false},
		{"last check is about another version", 38, `<!-- modavd: {"min_updater":"v0.38.0"} -->`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withSettings(t, SourceGitHub, "")
			f := newSources(t, 37, zipOf(t, 37, pkgFiles(37, nil), false))
			u := f.updater(writeRoot(t, 36, nil))
			if _, err := u.Prepare(context.Background()); err != nil {
				t.Fatal(err)
			}
			f.gh, f.note = tc.latest, tc.note
			if _, err := u.Check(context.Background()); err != nil {
				t.Fatal(err)
			}
			before := f.requests.Load()
			st, err := u.InstallHandoff(context.Background())
			if f.requests.Load() != before {
				t.Fatal("the hand-off asked a source")
			}
			if tc.refuse {
				if errs.CodeOf(err) != errs.NotReady || st.Updated || !isFile(u.Root.EmulatorExe()) {
					t.Fatalf("must refuse: %+v %v", st, err)
				}
				return
			}
			if err != nil || !st.Updated || st.CurrentVersion != "v0.37.0" {
				t.Fatalf("install: %+v %v", st, err)
			}
		})
	}
}
