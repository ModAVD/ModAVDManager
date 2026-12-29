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
	"modavd/internal/i18n"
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
			f := newSources(t, 38, zipOf(t, 38, pkgFiles(38, nil), false))
			f.note = tc.note
			u := f.updater(r)
			st, err := u.Prepare(context.Background())
			if !tc.refuse {
				if err != nil || st.PreparedVersion != "v0.38.0" {
					t.Fatalf("prepare: %+v %v", st, err)
				}
				return
			}
			if errs.CodeOf(err) != errs.NotReady || !strings.Contains(errs.As(err).Message, "先升级到 0.37.0") {
				t.Fatalf("must refuse: %v", err)
			}
			for _, part := range []string{"https://github.com/ModAVD/ModAVD/releases/tag/v0.37.0",
				"下载 0.37.0 版整包 ZIP", "关掉所有实例，从托盘菜单退出管理器，等半分钟", "删除原根目录中的 sdk\\emulator",
				"解压到原根目录并覆盖同名文件", "重开管理器后再更新到最新版"} {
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

// Installing a newer manager by hand must never satisfy the package prerequisite.
func TestMinUpdaterWithoutRootVersion(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	saved := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = saved })
	buildinfo.Version = "1.0.0"

	f := newSources(t, 56, zipOf(t, 56, pkgFiles(56, nil), false))
	f.note = `<!-- modavd: {"min_updater":"v0.54.0"} -->`
	u := f.updater(writeRoot(t, 54, nil))
	if st, err := u.Prepare(t.Context()); err != nil || st.PreparedVersion != "v0.56.0" {
		t.Fatalf("stage at the exact prerequisite: %+v %v", st, err)
	}
	for _, name := range []string{manifestName, "sdk/emulator/source.properties"} {
		if err := os.Remove(u.l.at(name)); err != nil {
			t.Fatal(err)
		}
	}
	if v, ok := LocalVersion(u.Root); ok {
		t.Fatalf("unexpected root version %v", v)
	}
	st, err := u.Check(t.Context())
	if err != nil || !st.UpdateAvailable || !st.UpdaterUpgradeRequired || !strings.Contains(st.Message, "0.54.0") ||
		!strings.Contains(st.Advice, "releases/tag/v0.54.0") {
		t.Fatalf("unknown installed version: %+v %v", st, err)
	}
	for _, action := range []struct {
		name string
		run  func(context.Context) (*Status, error)
	}{{"prepare", u.Prepare}, {"install", u.Install}, {"handoff", u.InstallHandoff}} {
		before := f.requests.Load()
		result, err := action.run(t.Context())
		if errs.CodeOf(err) != errs.NotReady || errs.As(err).Advice != st.Advice || result.Updated ||
			result.PreparedVersion != "v0.56.0" || f.requests.Load() > before+1 {
			t.Fatalf("%s did not preserve the stage and refuse before download/swap: %+v %v", action.name, result, err)
		}
	}
	// The check happens under swap locks too. Even without cached notes the
	// staged target retains the minimum it passed before the installation changed.
	if err := os.Remove(u.l.latestNotesPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := u.swapIn(t.Context()); errs.CodeOf(err) != errs.NotReady || read(t, u.Root, "sdk/emulator/emulator.exe") != "emulator mas-54" {
		t.Fatalf("actual swap: %v", err)
	}
	for _, min := range []string{"", "dev"} {
		if err := u.minUpdaterCheck(&release{minUpdater: min}); err != nil {
			t.Fatalf("ignored minimum %q: %v", min, err)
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
	if err != nil || st.Phase != phaseStaged || log.fullGets() != 0 || len(log.ranges) == 0 {
		t.Fatalf("range stage: %v %+v requests=%v", err, st, log.ranges)
	}
}

func TestNextOnlyBrokenMetadata(t *testing.T) {
	u := e33Updater(t)
	if err := os.WriteFile(u.Root.MetadataPath(), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := u.checkMetadata()
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(errs.As(err).Advice, "恢复或修复实例清单") ||
		strings.Contains(err.Error(), "删") || strings.Contains(u.notUpdatable(), "删") {
		t.Fatalf("must request repair even without registered instances: %v", err)
	}
	// Every entry says where the file is broken and what to do, not only that it is.
	want := errs.OutputOf(err)
	if want == "" {
		t.Fatal("no position in the metadata error")
	}
	for name, run := range map[string]func(context.Context) (*Status, error){
		"prepare": u.Prepare, "install": u.Install, "handoff": u.InstallHandoff, "prepare handoff": u.PrepareHandoff,
	} {
		st, err := run(t.Context())
		if errs.CodeOf(err) != errs.NotReady || errs.OutputOf(err) != want || !strings.Contains(errs.As(err).Advice, "mas-avd.json") {
			t.Errorf("%s: %v, output %q", name, err, errs.OutputOf(err))
		}
		if st.Updatable || st.NotUpdatableReason == "" || !strings.Contains(st.Advice, "mas-avd.json") {
			t.Errorf("%s status: %+v", name, st)
		}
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
	if err != nil || !st.Updated || scans < 2 {
		t.Fatalf("must retain at install: %+v %v scans=%d", st, err, scans)
	}
	if !isFile(u.Root.EmulatorExe()) || !isFile(filepath.Join(u.l.emulator(), retainedClassicFile)) {
		t.Fatal("racing Classic creation lost its engine")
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
			if v, ok := LocalVersion(r); !ok || v != releaseVersion(0, 36, 0) {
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
				if !ok || v != releaseVersion(0, 37, 0) || err != nil {
					t.Fatalf("installed version after the manual upgrade: %v %v, min_updater check: %v", v, ok, err)
				}
			} else if v == releaseVersion(0, 37, 0) || errs.CodeOf(err) != errs.NotReady {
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
	if v, _ := LocalVersion(u.Root); v != releaseVersion(0, 36, 0) {
		t.Fatalf("installed anyway: %v", v)
	}
	if v, ok := u.l.stagedVersion(); !ok || v != releaseVersion(0, 37, 0) {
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

func TestCheckMinUpdaterPreservesAvailable(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	for _, tc := range []struct {
		min     string
		blocked bool
	}{{"v0.37.0", true}, {"v0.36.0", false}, {"", false}} {
		r := writeRoot(t, 36, nil)
		f := newSources(t, 38, zipOf(t, 38, pkgFiles(38, nil), false))
		if tc.min != "" {
			f.note = fmt.Sprintf(`<!-- modavd: {"min_updater":%q} -->`, tc.min)
		}
		st, err := f.updater(r).Check(t.Context())
		if err != nil || !st.UpdateAvailable || st.UpdaterUpgradeRequired != tc.blocked ||
			st.RequiredUpdater != tc.min || strings.Contains(st.Message, "须先升级") != tc.blocked || f.requests.Load() != 2 { // MirrorChyan, then GitHub
			t.Fatalf("check min %q: %+v %v", tc.min, st, err)
		}
	}
}

// The Check result consumed by settings and the CLI refusal describe the same
// root and the same intermediate ZIP, including fail-closed registration errors.
func TestMinUpdaterAdviceWithClassic(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	f := newSources(t, 38, zipOf(t, 38, pkgFiles(38, nil), false))
	f.note = `<!-- modavd: {"min_updater":"v0.37.0"} -->`
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, r *root.Root)
		warn  bool
	}{
		{name: "without Android 14", setup: func(t *testing.T, r *root.Root) {
			// writeRoot seeds an unregistered instance disk, which is intentionally
			// ambiguous to the existing detector. Start with no AVD home instead.
			if err := os.Rename(r.AvdHome(), filepath.Join(r.Dir, "fixture-unused-avd")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "with Android 14", setup: registerClassic, warn: true},
		{name: "unreadable registration", setup: func(t *testing.T, r *root.Root) {
			if err := os.Mkdir(avd.IniPath(r, 6), 0o755); err != nil {
				t.Fatal(err)
			}
		}, warn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := writeRoot(t, 36, nil)
			if tc.setup != nil {
				tc.setup(t, r)
			}
			u := f.updater(r)
			st, err := u.Check(t.Context())
			if err != nil || !st.UpdateAvailable || !st.UpdaterUpgradeRequired {
				t.Fatalf("check: %+v %v", st, err)
			}
			checkedAdvice := st.Advice
			st, err = u.Prepare(t.Context())
			if errs.CodeOf(err) != errs.NotReady || checkedAdvice == "" || checkedAdvice != errs.As(err).Advice {
				t.Fatalf("check advice %q, prepare: %+v %v", checkedAdvice, st, err)
			}
			english := i18n.Localize(i18n.English, &Status{Advice: checkedAdvice}).(*Status).Advice
			if !strings.Contains(checkedAdvice, "releases/tag/v0.37.0") ||
				!strings.Contains(english, "Download the full 0.37.0 ZIP") ||
				strings.Contains(checkedAdvice, "会自动保留") || strings.Contains(english, "automatically") {
				t.Fatalf("wrong intermediate advice: %q / %q", checkedAdvice, english)
			}
			mention := strings.Index(checkedAdvice, "整包必须带经典引擎")
			deletion := strings.Index(checkedAdvice, `删除原根目录中的 sdk\emulator`)
			if (mention >= 0) != tc.warn || deletion < 0 || mention >= deletion ||
				strings.Contains(english, "must include the Classic engine") != tc.warn {
				t.Fatalf("wrong Classic warning (want %v): %q / %q", tc.warn, checkedAdvice, english)
			}
		})
	}
}

func TestMinUpdaterFinishUsesCurrentVersion(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	f := newSources(t, 38, zipOf(t, 38, pkgFiles(38, nil), false))
	f.note = `<!-- modavd: {"min_updater":"v0.37.0"} -->`
	old := f.updater(writeRoot(t, 36, nil))
	current := f.updater(writeRoot(t, 37, nil))
	check, err := old.Check(t.Context())
	if err != nil || !check.UpdaterUpgradeRequired || check.Advice == "" {
		t.Fatalf("old check: %+v %v", check, err)
	}
	after := current.finish(check)
	if !after.UpdateAvailable || after.UpdaterUpgradeRequired || after.Advice != "" {
		t.Fatalf("carried forward a stale minimum after reaching it: %+v", after)
	}
	after = old.finish(after)
	if !after.UpdateAvailable || !after.UpdaterUpgradeRequired || after.Advice == "" {
		t.Fatalf("failed to restore the minimum after seeing an older root: %+v", after)
	}
}

// Checking a newer release still identifies it, but a developer root using
// a custom SDK cannot update in place and must never get manual-overlay advice.
func TestMinUpdaterCustomSDKRootSuppressesAdvice(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	r := writeRoot(t, 36, nil)
	if err := os.WriteFile(r.MetadataPath(), []byte(`{"sdkRoot":"custom-sdk"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newSources(t, 38, zipOf(t, 38, pkgFiles(38, nil), false))
	f.note = `<!-- modavd: {"min_updater":"v0.37.0", "next_only":true} -->`
	u := f.updater(r)
	st, err := u.Check(t.Context())
	if err != nil || st.Updatable || !st.UpdateAvailable || st.CurrentVersion != "v0.36.0" ||
		st.RequiredUpdater != "v0.37.0" || !st.NextOnly || !strings.Contains(st.NotUpdatableReason, "sdkRoot") ||
		st.UpdaterUpgradeRequired || st.Advice != "" || strings.Contains(st.Message, "须先升级") || f.requests.Load() != 2 { // MirrorChyan, then GitHub
		t.Fatalf("custom SDK root check: %+v %v", st, err)
	}
	st.UpdaterUpgradeRequired, st.Advice = true, "stale overlay advice"
	if got := u.finish(st); got.UpdaterUpgradeRequired || got.Advice != "" {
		t.Fatalf("custom SDK root carried stale advice: %+v", got)
	}
}
