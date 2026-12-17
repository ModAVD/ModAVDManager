//go:build windows

package update

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/errs"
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
			if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "先升级到 0.37.0") ||
				!strings.Contains(err.Error(), "再升到这一版") {
				t.Fatalf("must refuse: %v", err)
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

// TestNextOnlyFlagGuard: the machine line's next_only refuses before the download when the root has a classic
// instance, and names it.
func TestNextOnlyFlagGuard(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	r := writeRoot(t, 36, nil) // instance 6 is classic
	f := newSources(t, 37, zipOf(t, 37, pkgFiles(37, nil), false))
	f.note = `<!-- modavd: {"next_only":true} -->`
	u := f.updater(r)
	st, err := u.Prepare(context.Background())
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "只带新引擎") ||
		!strings.Contains(err.Error(), "编号 6") {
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
	payload := func(t *testing.T) map[string]string {
		files := e33Files(t, 37, false, true)
		p := merged(files)
		p[manifestName] = e33Manifest(t, 37, files, false, true, nil)
		return p
	}
	t.Run("classic instance blocks", func(t *testing.T) {
		u := e33Updater(t)
		err := e33Stage(t, u, 37, payload(t), false, "v0.37.0")
		if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "编号 6") {
			t.Fatalf("must refuse: %v", err)
		}
		if !isFile(u.Root.EmulatorExe()) || read(t, u.Root, "说明.txt") != "ModAVD 0.36.0\n" {
			t.Fatal("installed files changed")
		}
		if phaseOf(u.l.readState()) != phaseIdle {
			t.Fatalf("phase %s", phaseOf(u.l.readState()))
		}
	})
	t.Run("Next instance goes on", func(t *testing.T) {
		u := e33Updater(t)
		nextInstance(t, u.Root, 6)
		if err := e33Stage(t, u, 37, payload(t), false, "v0.37.0"); err != nil {
			t.Fatalf("stage: %v", err)
		}
		if st, err := u.InstallHandoff(context.Background()); err != nil || !st.Updated {
			t.Fatalf("install: %+v %v", st, err)
		}
	})
	t.Run("no instances goes on", func(t *testing.T) {
		u := e33Updater(t)
		if err := os.WriteFile(u.Root.MetadataPath(), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := e33Stage(t, u, 37, payload(t), false, "v0.37.0"); err != nil {
			t.Fatalf("stage: %v", err)
		}
	})
}

// TestNextOnlyInstallGuard: a Next-only package staged by an earlier run is still refused at install time when
// a classic instance exists, and nothing is swapped.
func TestNextOnlyInstallGuard(t *testing.T) {
	u := e33Updater(t)
	nextInstance(t, u.Root, 6)
	files := e33Files(t, 37, false, true)
	payload := merged(files)
	payload[manifestName] = e33Manifest(t, 37, files, false, true, nil)
	if err := e33Stage(t, u, 37, payload, false, "v0.37.0"); err != nil {
		t.Fatal(err)
	}
	// A classic instance appears while the package waits.
	b, err := os.ReadFile(u.Root.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u.Root.MetadataPath(), []byte(strings.Replace(string(b), `"engine":"next"`, `"engine":"classic"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := u.InstallHandoff(context.Background())
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "编号 6") || st.Updated {
		t.Fatalf("must refuse at install: %+v %v", st, err)
	}
	if !isFile(u.Root.EmulatorExe()) {
		t.Fatal("classic engine was replaced")
	}
	if _, err := os.Stat(filepath.Join(u.Root.Dir, ".update", "stage", "emulator")); err != nil {
		t.Fatalf("the verified stage must stay: %v", err)
	}
}
