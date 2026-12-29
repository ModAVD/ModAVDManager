package update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Build the same package through GitHub ranges and a MirrorChyan patch.
// Both reuse qemu-img.exe, even when the sidecar is new.
func stageQemuImage(t *testing.T, mode string, base, target map[string]string, before func(layout)) *Updater {
	t.Helper()
	withSettings(t, SourceGitHub, "")
	r := writeRoot(t, 36, base)
	files := pkgFiles(37, target)
	var data []byte
	if mode == "incremental" {
		payload := pkgFiles(37, nil)
		payload[manifestName] = string(manifestFor(37, files))
		changes := map[string][]string{}
		for name := range payload {
			changes["modified"] = append(changes["modified"], name)
		}
		for name, value := range target {
			if old, ok := base[name]; !ok {
				changes["added"] = append(changes["added"], name)
			} else if old != value {
				changes["modified"] = append(changes["modified"], name)
			} else {
				continue
			}
			payload[name] = value
		}
		for name := range base {
			if _, ok := target[name]; !ok {
				changes["deleted"] = append(changes["deleted"], name)
			}
		}
		b, err := json.Marshal(changes)
		if err != nil {
			t.Fatal(err)
		}
		payload["changes.json"] = string(b)
		data = zipOf(t, 37, payload, true)
	} else {
		data = zipOf(t, 37, files, false)
	}
	u := newSources(t, 37, data).updater(r)
	rel, err := u.githubLatest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if mode == "incremental" {
		rel.source = SourceMirrorChyan
		rel.incremental = true
		rel.base = releaseVersion(0, 36, 0)
		if err := os.MkdirAll(u.l.download(), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(u.l.downloadAt(rel.assetName), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	before(u.l)
	if err := u.stage(t.Context(), rel, &Status{}); err != nil {
		t.Fatal(err)
	}
	if stagedMode(u) != mode {
		t.Fatalf("expected %s, got %s", mode, stagedMode(u))
	}
	if err := u.l.checkStaged(u.l.readState()); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestQemuManifest(t *testing.T) {
	const image = "sdk/emulator/qemu-img.exe"
	const sidecar = image + ".manifest"
	const other = "sdk/emulator/other.exe"
	old := time.Unix(1600000000, 0)
	for _, mode := range []string{"range", "incremental"} {
		for _, tc := range []struct{ name, from, to string }{
			{"add", "", "utf8"},
			{"modify", "old", "utf8"},
			{"already-installed", "utf8", "utf8"},
			{"absent", "", ""},
			{"removed", "old", ""},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				base := merged(bigFiles(5, 1, 64<<10), map[string]string{image: "unchanged", other: "unchanged", other + ".manifest": "old"})
				target := merged(base)
				target[other+".manifest"] = "new"
				if tc.from != "" {
					base[sidecar] = tc.from
				}
				if tc.to != "" {
					target[sidecar] = tc.to
				}
				u := stageQemuImage(t, mode, base, target, func(l layout) {
					for _, name := range []string{image, other} {
						if err := os.Chtimes(l.at(name), old, old); err != nil {
							t.Fatal(err)
						}
					}
				})
				check := func(p string, fresh bool) {
					t.Helper()
					st, err := os.Stat(p)
					if err != nil {
						t.Fatal(err)
					}
					if changed := !st.ModTime().Equal(old); changed != fresh {
						t.Errorf("%s time %v, want fresh=%v", p, st.ModTime(), fresh)
					}
				}
				check(filepath.Join(u.l.stageEmulator(), "qemu-img.exe"), tc.to != "")
				check(filepath.Join(u.l.stageEmulator(), "other.exe"), false)
				check(u.l.at(image), false)
				if tc.name == "add" {
					u.cutSwap(t, 1)
					if err := removeTree(u.l.stage()); err != nil {
						t.Fatal(err)
					}
					if _, err := u.recover(); err != nil {
						t.Fatal(err)
					}
					check(u.l.at(image), false)
					if lexists(u.l.at(sidecar)) {
						t.Fatal("sidecar leaked into the restored SDK")
					}
				}
			})
		}
	}
}

func TestQemuManifestRejectsLinkedDestination(t *testing.T) {
	r := writeRoot(t, 36, map[string]string{qemuImageExe: "disk tool"})
	l := layout{root: r.Dir}
	dst := l.pkgAt(qemuImageExe)
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		t.Fatal(err)
	}
	victim := l.at("unrelated")
	if err := os.WriteFile(victim, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(victim, dst); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if err := l.copyPackageFile(qemuImageExe, true); err == nil {
		t.Fatal("replaced an existing file")
	}
	if got := read(t, r, "unrelated"); got != "keep" {
		t.Fatal("changed the hard link target")
	}
}

func TestQemuManifestRootAlias(t *testing.T) {
	r := writeRoot(t, 36, map[string]string{qemuImageExe: "disk tool"})
	l := layout{root: updatePathAlias(t, r.Dir, "junction")}
	if err := l.copyPackageFile(qemuImageExe, true); err != nil {
		t.Fatal(err)
	}
	if got := read(t, r, updateDirName+"/pkg/"+qemuImageExe); got != "disk tool" {
		t.Fatal("bad staged copy through root alias")
	}
	other := layout{root: t.TempDir()}
	alias := updatePathAlias(t, r.SDK(), "junction")
	if err := os.Rename(alias, other.at("sdk")); err != nil {
		t.Fatal(err)
	}
	if err := other.copyPackageFile(qemuImageExe, true); err == nil {
		t.Fatal("followed a junction within the SDK")
	}
}
