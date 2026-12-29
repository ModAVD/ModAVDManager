package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
)

// The tests of the ZIP packages run on every computer; those of the Linux package say so (asLinuxPackage).
func init() { linuxPackages = false }

func asLinuxPackage(t *testing.T) {
	t.Helper()
	isolateRetrySettings(t)
	packages, suffix, storage := linuxPackages, platform, protectedStorage
	linuxPackages, platform, protectedStorage = true, linuxPackageSuffix, func() bool { return false }
	t.Cleanup(func() { linuxPackages, platform, protectedStorage = packages, suffix, storage })
}

func needsExchange(t *testing.T) {
	t.Helper()
	if _, err := pathID(t.TempDir()); errors.Is(err, errors.ErrUnsupported) {
		t.Skip("no exchange of files on this computer")
	}
}

var oldLinux, newLinux = releaseVersion(0, 70, 0), releaseVersion(0, 71, 0)

// linuxFixture is what a package of v consists of: path -> content, "-> name" for a link. The new version has a file and
// a folder at the top and a front end that the old one does not have, and lacks some that the old one has.
func linuxFixture(v Version) map[string]string {
	files := map[string]string{
		"LICENSE": "license", "NOTICE": "notice", "README.md": "readme", "README.en.md": "readme", "LICENSES/Fishtank-NOTICE.txt": "fishtank",
		"modavd": "cli", "modavd-gui": "gui", "install-desktop.sh": "sh",
		"ui/flutter/modavd_fluent": "flutter", "ui/flutter/lib/libapp.so": "app", "ui/flutter/data/icudtl.dat": "icu",
		"ui/fishtank/fishtank": "window", "ui/fishtank/lib64/libsample.so.1": "library", "ui/fishtank/lib64/libsample.so": "-> libsample.so.1",
	}
	if v == newLinux {
		delete(files, "NOTICE")
		delete(files, "LICENSES/Fishtank-NOTICE.txt")
		delete(files, "ui/flutter/data/icudtl.dat")
		files["CHANGES.md"] = "changes"
		files["share/icon.png"] = "icon"
		files["ui/other/run"] = "another front end"
		files["ui/flutter/data/engine-next/digitalis/SHA256SUMS"] = "sums"
	}
	for name, content := range files {
		if !strings.HasPrefix(content, "-> ") && name != "LICENSE" {
			files[name] = content + " " + v.Display()
		}
	}
	return files
}

func linuxManifestOf(v Version, files map[string]string) []byte {
	list := map[string]map[string]any{}
	for name, content := range files {
		if link, ok := strings.CutPrefix(content, "-> "); ok {
			list[name] = map[string]any{"link": link}
		} else {
			list[name] = map[string]any{"size": len(content), "sha256": hashBytes([]byte(content))}
		}
	}
	raw, err := json.Marshal(map[string]any{"version": v.Display(), "platform": "linux-x64", "inputs": map[string]any{"x": 1}, "files": list})
	if err != nil {
		panic(err)
	}
	return raw
}

// linuxArchive packs files as ports/linux/package.py does; extra entries come last.
func linuxArchive(t *testing.T, v Version, files map[string]string, extra ...tar.Header) []byte {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tw := tar.NewWriter(gz)
	top := "ModAVD-" + v.Display() + "-linux-x64/"
	add := func(h tar.Header, content string) {
		h.Size = int64(len(content))
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); content != "" && err != nil {
			t.Fatal(err)
		}
	}
	add(tar.Header{Name: top, Typeflag: tar.TypeDir, Mode: 0o755}, "")
	add(tar.Header{Name: top + "sdk/", Typeflag: tar.TypeDir, Mode: 0o755}, "")
	add(tar.Header{Name: top + "ui/", Typeflag: tar.TypeDir, Mode: 0o755}, "")
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if link, ok := strings.CutPrefix(files[name], "-> "); ok {
			add(tar.Header{Name: top + name, Typeflag: tar.TypeSymlink, Linkname: link}, "")
			continue
		}
		mode := int64(0o644)
		if slices.Contains(linuxPrograms, name) {
			mode = 0o775
		}
		add(tar.Header{Name: top + name, Mode: mode}, files[name])
	}
	if _, ok := files[manifestName]; !ok {
		add(tar.Header{Name: top + manifestName, Mode: 0o644}, string(linuxManifestOf(v, files)))
	}
	for _, h := range extra {
		content := ""
		if h.Typeflag == 0 || h.Typeflag == tar.TypeReg {
			content = "extra"
		}
		h.Name = top + h.Name
		add(h, content)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

// tree is everything under dir: folders, contents, links and, on Linux, who may run a file.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			out[rel] = "folder"
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(p)
			out[rel] = "-> " + link
			return err
		default:
			b, err := os.ReadFile(p)
			out[rel] = string(b)
			if runtime.GOOS != "windows" && info.Mode()&0o111 != 0 {
				out[rel] += " (executable)"
			}
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameFiles(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	for name := range want {
		if got[name] != want[name] {
			t.Errorf("%s: %s is %q, want %q", what, name, got[name], want[name])
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s: %s is left over", what, name)
		}
	}
}

func TestLinuxPackageRoundTrip(t *testing.T) {
	for _, v := range []Version{oldLinux, newLinux} {
		dir := filepath.Join(t.TempDir(), "stage")
		m, err := unpackLinuxPackage(t.Context(), bytes.NewReader(linuxArchive(t, v, linuxFixture(v))), dir, v)
		if err != nil {
			t.Fatal(errs.LogText(err))
		}
		if m.version != v || len(m.Files) != len(linuxFixture(v)) {
			t.Fatalf("manifest %+v", m)
		}
		units := m.units()
		if units[len(units)-1] != linuxManagerFile || !slices.Contains(units, "ui/flutter") || slices.Contains(units, "ui") || !slices.Contains(units, manifestName) {
			t.Errorf("units %q", units)
		}
		if runtime.GOOS == "windows" {
			continue
		}
		for name, want := range map[string]fs.FileMode{"modavd-gui": 0o755, "ui/fishtank/fishtank": 0o755, "LICENSE": 0o644, "ui/flutter/lib/libapp.so": 0o644} {
			if st, err := os.Stat(filepath.Join(dir, name)); err != nil || st.Mode().Perm()&0o700 != want&0o700 {
				t.Errorf("%s: %v %v", name, st.Mode(), err)
			}
		}
	}
}

func TestLinuxPackageRefusesUnsafeArchives(t *testing.T) {
	good := linuxFixture(newLinux)
	refused := func(what string, raw []byte, version Version) {
		t.Helper()
		parent := t.TempDir()
		_, err := unpackLinuxPackage(t.Context(), bytes.NewReader(raw), filepath.Join(parent, "a", "stage"), version)
		if errs.CodeOf(err) != errs.UpdateRejected {
			t.Errorf("%s: %v", what, err)
		}
		for name, content := range tree(t, parent) {
			if name != "." && name != "a" && name != "a/stage" && !strings.HasPrefix(name, "a/stage/") {
				t.Errorf("%s: wrote %s", what, name)
			}
			if link, ok := strings.CutPrefix(content, "-> "); ok && (strings.ContainsAny(link, `/\`) || filepath.Base(name) == link) {
				t.Errorf("%s: made the link %s %s", what, name, content)
			}
		}
	}
	for _, h := range []tar.Header{
		{Name: "../outside"}, {Name: "../../outside"}, {Name: "/etc/passwd"}, {Name: "ui/flutter/../../outside"}, {Name: "ui//flutter/x"},
		{Name: `ui\flutter\x`}, {Name: "C:x"}, {Name: "ui/flutter/a\nb"},
		{Name: "sdk/emulator/emulator"}, {Name: "SDK/x"}, {Name: "avd/mas_0.avd/userdata.img"}, {Name: "mas-avd.json"}, {Name: "logs/x"},
		{Name: ".update/state.json"}, {Name: ".modavd-updating/exchange.json"}, {Name: "ui"},
		{Name: "ui/flutter/extra"}, {Name: "extra"}, {Name: "ui/extra/x"}, {Name: "modavd"}, {Name: "ui/flutter/lib"}, {Name: "modavd", Typeflag: tar.TypeDir}, {Name: "MODAVD"}, {Name: "ui/Flutter/modavd_fluent"}, {Name: "modavd/x"},
		{Name: "ui/flutter/pipe", Typeflag: tar.TypeFifo}, {Name: "ui/flutter/null", Typeflag: tar.TypeChar}, {Name: "ui/flutter/disk", Typeflag: tar.TypeBlock},
		{Name: "ui/flutter/hard", Typeflag: tar.TypeLink, Linkname: "modavd"},
		{Name: "ui/fishtank/lib64/link", Typeflag: tar.TypeSymlink, Linkname: "../../../../etc"},
		{Name: "ui/fishtank/lib64/liba.so", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "ui/fishtank/lib64/liba.so", Typeflag: tar.TypeSymlink, Linkname: "../libb.so"},
		{Name: "ui/fishtank/lib64/liba.so", Typeflag: tar.TypeSymlink, Linkname: "liba.so"},
		{Name: "ui/fishtank/lib64/liba.so", Typeflag: tar.TypeSymlink, Linkname: "libsample.so.1"}, // not in the manifest
		{Name: "ui/more", Typeflag: tar.TypeSymlink, Linkname: "libsample.so.1"},
		{Name: "libx.so", Typeflag: tar.TypeSymlink, Linkname: "liby.so"},
	} {
		refused(fmt.Sprintf("%q -> %q", h.Name, h.Linkname), linuxArchive(t, newLinux, good, h), newLinux)
	}

	raw := linuxArchive(t, newLinux, good)
	refused("another version", raw, oldLinux)
	refused("cut off", raw[:len(raw)-5], newLinux)
	refused("bad checksum", append(slices.Clone(raw[:len(raw)-8]), 1, 2, 3, 4, raw[len(raw)-4], raw[len(raw)-3], raw[len(raw)-2], raw[len(raw)-1]), newLinux)
	refused("not an archive", []byte("<html>"), newLinux)

	without := maps.Clone(good)
	delete(without, "modavd-gui")
	refused("no manager", linuxArchive(t, newLinux, without), newLinux)
	for what, change := range map[string]func(map[string]string){
		"content":             func(f map[string]string) { f["modavd"] = "CLI" + f["modavd"][3:] },
		"missing":             func(f map[string]string) { delete(f, "ui/flutter/lib/libapp.so") },
		"link instead":        func(f map[string]string) { f["ui/flutter/lib/libapp.so"] = "-> libother.so" },
		"link to a link":      func(f map[string]string) { f["ui/fishtank/lib64/libsample.so.1"] = "-> libsample.so" },
		"another link target": func(f map[string]string) { f["ui/fishtank/lib64/libsample.so"] = "-> libsample.so.2" },
	} {
		files := maps.Clone(good)
		change(files)
		files[manifestName] = string(linuxManifestOf(newLinux, good))
		refused(what, linuxArchive(t, newLinux, files), newLinux)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := unpackLinuxPackage(ctx, bytes.NewReader(raw), filepath.Join(t.TempDir(), "x"), newLinux); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	saved := diskFree
	diskFree = func(string) (uint64, error) { return linuxSpaceMargin, nil }
	defer func() { diskFree = saved }()
	if _, err := unpackLinuxPackage(t.Context(), bytes.NewReader(raw), filepath.Join(t.TempDir(), "x"), newLinux); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Errorf("no space: %v", err)
	}
}

func TestLinuxManifestRefusesUnsafeLists(t *testing.T) {
	digest := strings.Repeat("a", 64)
	file := func(size int) map[string]any { return map[string]any{"size": size, "sha256": digest} }
	base := func() map[string]any {
		return map[string]any{"modavd": file(1), "modavd-gui": file(1), "ui/x/lib/liba.so.1": file(1)}
	}
	write := func(content any) string {
		dir := t.TempDir()
		raw, err := json.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, manifestName), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	if _, err := readLinuxManifest(write(map[string]any{"version": "0.71.0", "platform": "linux-x64", "files": base()})); err != nil {
		t.Fatal(err)
	}
	for name, entry := range map[string]any{
		"sdk/emulator/emulator": file(1), "Avd/x": file(1), "mas-avd.json": file(1), "MAS-AVD.JSON": file(1), "downloads/x": file(1), ".update/x": file(1), ".x": file(1),
		"../x": file(1), "/x": file(1), "a/../x": file(1), "a//x": file(1), "./x": file(1), "": file(1), ".": file(1), "a\\x": file(1), "a:x": file(1), "ui": file(1),
		manifestName: file(1), "ModAVD-Manifest.json": file(1), "MODAVD": file(1), "ui/X/y": file(1), "modavd/x": file(1),
		"big": file(maxLinuxFile + 1), "negative": file(-1), "nodigest": map[string]any{"size": 1}, "upper": map[string]any{"size": 1, "sha256": strings.Repeat("A", 64)},
		"ui/x/lib/libb.so": map[string]any{"link": "../liba.so.1"}, "ui/x/lib/libc.so": map[string]any{"link": "/liba.so.1"},
		"ui/x/lib/libd.so": map[string]any{"link": "libmissing.so"}, "ui/x/libe.so": map[string]any{"link": "liba.so.1"},
		"ui/x/lib/libf.so": map[string]any{"link": "liba.so.1", "size": 1},
	} {
		files := base()
		files[name] = entry
		if _, err := readLinuxManifest(write(map[string]any{"version": "0.71.0", "platform": "linux-x64", "files": files})); err == nil {
			t.Errorf("accepted %q %v", name, entry)
		}
	}
	for what, m := range map[string]map[string]any{
		"another computer": {"version": "0.71.0", "platform": "win-x64", "files": base()},
		"no computer":      {"version": "0.71.0", "files": base()},
		"tag as version":   {"version": "v0.71.0", "platform": "linux-x64", "files": base()},
		"no version":       {"platform": "linux-x64", "files": base()},
		"no files":         {"version": "0.71.0", "platform": "linux-x64"},
	} {
		if _, err := readLinuxManifest(write(m)); err == nil {
			t.Errorf("accepted %s", what)
		}
	}
}

// linuxSource answers as api.github.com and github.com do.
type linuxSource struct {
	t        *testing.T
	releases []any
	archive  []byte
	asked    int
}

func linuxReleaseOf(v Version, archive []byte, more map[string]any) map[string]any {
	name := "ModAVD-" + v.Display() + "-linux-x64.tar.gz"
	r := listedRelease(v.String(), more, "ModAVD-"+v.Display()+"-win-x64.zip")
	r["assets"] = append(r["assets"].([]any), map[string]any{"id": 9, "name": name, "size": len(archive), "digest": "sha256:" + hashBytes(archive),
		"browser_download_url": "https://github.com/ModAVD/ModAVD/releases/download/" + v.String() + "/" + name})
	return r
}

func (s *linuxSource) RoundTrip(req *http.Request) (*http.Response, error) {
	s.asked++
	switch {
	case req.URL.String() == "https://api.github.com/repos/ModAVD/ModAVD/releases?per_page=100":
		raw, err := json.Marshal(s.releases)
		if err != nil {
			s.t.Error(err)
		}
		return retryTextResponse(req, http.StatusOK, string(raw), "application/json"), nil
	case req.URL.Host == "github.com" && strings.HasSuffix(req.URL.Path, "-linux-x64.tar.gz"):
		resp := retryTextResponse(req, http.StatusOK, string(s.archive), "application/gzip")
		resp.ContentLength = int64(len(s.archive))
		return resp, nil
	}
	s.t.Errorf("unexpected request %s", req.URL)
	return nil, errors.New("unexpected request")
}

func (s *linuxSource) configure(u *Updater) { u.httpClient = &http.Client{Transport: s} }

func TestLinuxCheckTakesHighestPackageWithDigest(t *testing.T) {
	asLinuxPackage(t)
	r := installLinuxPackage(t)
	data := []byte("data")
	noDigest := linuxReleaseOf(releaseVersion(0, 74, 0), data, nil)
	delete(noDigest["assets"].([]any)[1].(map[string]any), "digest")
	want := linuxReleaseOf(newLinux, data, map[string]any{"body": `<!-- modavd: {"min_updater":"0.54.0","next_only":true} -->`})
	s := &linuxSource{t: t, releases: []any{
		listedRelease("v0.75.0", nil, "ModAVD-0.75.0-win-x64.zip", "ModAVD-0.75.0-linux-x64.zip"),
		noDigest,
		linuxReleaseOf(releaseVersion(0, 73, 0), data, map[string]any{"draft": true}),
		linuxReleaseOf(releaseVersion(0, 72, 0), data, map[string]any{"prerelease": true}),
		linuxReleaseOf(oldLinux, data, nil), want,
	}}
	u := New(r, nil, Options{})
	s.configure(u)
	st, err := u.Check(t.Context())
	if err != nil || !st.LinuxPackage || !st.Updatable || !st.UpdateAvailable || st.CurrentVersion != "v0.70.0" || st.LatestVersion != "v0.71.0" ||
		st.LatestSource != SourceGitHub || st.UpdaterUpgradeRequired || s.asked != 1 {
		t.Fatalf("%+v %v, %d requests", st, err, s.asked)
	}
	sum, _ := hex.DecodeString(hashBytes(data))
	if st.PackageID != "v0.71.0@"+base64.RawURLEncoding.EncodeToString(sum) {
		t.Errorf("package_id %q", st.PackageID)
	}

	s.releases = s.releases[:5] // nothing newer
	if st, err = u.Check(t.Context()); err != nil || st.UpdateAvailable || st.PackageID != "" || !strings.Contains(st.Message, "已经是最新版本") {
		t.Errorf("%+v %v", st, err)
	}
	s.releases = []any{linuxReleaseOf(newLinux, data, map[string]any{"body": `<!-- modavd: {"min_updater":"0.71.0"} -->`})}
	if st, err = u.Check(t.Context()); err != nil || !st.UpdaterUpgradeRequired || !strings.Contains(st.Advice, "Linux x64") || strings.Contains(st.Advice, "托盘") {
		t.Errorf("%+v %v", st, err)
	}

	// Not every release has a Linux package. That none of the recent ones has is an answer, not a failure.
	s.releases = []any{listedRelease("v0.75.0", nil, "ModAVD-0.75.0-win-x64.zip")}
	if st, err = u.Check(t.Context()); err != nil || !st.Checked || st.CheckError != "" || st.UpdateAvailable || st.LatestVersion != "" || st.Message == "" {
		t.Errorf("%+v %v", st, err)
	}
	s.releases = []any{}
	if st, err = u.Check(t.Context()); errs.CodeOf(err) != errs.UpdateUnavailable || st.Checked {
		t.Errorf("an empty list: %+v %v", st, err)
	}
}

// A root that is not a Linux package is never compared with one, and the command line replaces no package.
func TestLinuxUpdateNeedsAPackage(t *testing.T) {
	asLinuxPackage(t)
	for what, manifest := range map[string]string{
		"SDK only":         "",
		"another computer": `{"version":"0.70.0","platform":"win-x64","files":{}}`,
		"damaged":          `{"version":"0.70.0","platform":"linux-x64","files":{`,
	} {
		r := &root.Root{Dir: t.TempDir()}
		if err := os.MkdirAll(filepath.Join(r.Dir, "sdk", "emulator"), 0o755); err != nil {
			t.Fatal(err)
		}
		if manifest != "" {
			if err := os.WriteFile(filepath.Join(r.Dir, manifestName), []byte(manifest), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		before := tree(t, r.Dir)
		s := &linuxSource{t: t}
		p := NewLinuxUpdate(r, nil)
		p.configure = s.configure
		st, err := p.Check(t.Context())
		if errs.CodeOf(err) != errs.NotReady || st.Updatable || st.Checked || st.CurrentVersion != "" || !st.LinuxPackage || st.Advice == "" ||
			!strings.Contains(st.NotUpdatableReason, "Linux x64 整包") {
			t.Errorf("%s: %+v %v", what, st, err)
		}
		if _, _, err := p.Prepare(t.Context(), "v0.71.0@x", func(Progress) {}); errs.CodeOf(err) != errs.NotReady {
			t.Errorf("%s: prepare %v", what, err)
		}
		if s.asked != 0 {
			t.Errorf("%s: %d requests", what, s.asked)
		}
		if action, err := p.Start(""); action != LinuxGo || err != nil {
			t.Errorf("%s: start %v %v", what, action, err)
		}
		sameFiles(t, what, tree(t, r.Dir), before)
	}

	r := installLinuxPackage(t)
	before := tree(t, r.Dir)
	u := New(r, nil, Options{})
	(&linuxSource{t: t}).configure(u)
	for name, call := range map[string]func(context.Context) (*Status, error){"prepare": u.Prepare, "install": u.Install, "handoff": u.InstallHandoff, "recover": u.Recover} {
		if st, err := call(t.Context()); errs.CodeOf(err) != errs.Unsupported || errs.As(err).Advice == "" || st.CurrentVersion != "v0.70.0" {
			t.Errorf("%s: %+v %v", name, st, err)
		}
	}
	sameFiles(t, "command line", tree(t, r.Dir), before)
}

// The proxy and the download mirror are saved on Linux; what needs protected storage is refused and changes nothing.
func TestLinuxCannotSaveCredentials(t *testing.T) {
	if !supported() {
		t.Skip("no update settings on this computer")
	}
	asLinuxPackage(t)
	proxy, off, github, mirror, secret := "127.0.0.1:7890", "off", SourceGitHub, SourceMirrorChyan, "abc"
	if s, err := SaveCredentials(SettingsChange{Source: &github, Proxy: &proxy, GitHubMirror: &off}); err != nil || !s.HasProxy() || s.GitHubMirrorMode() != "off" {
		t.Fatalf("%v %v", s, err)
	}
	before, err := os.ReadFile(settingsPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []SettingsChange{{Source: &mirror}, {CDK: &secret}, {GitHubToken: &secret}} {
		if _, err := SaveCredentials(change); errs.CodeOf(err) != errs.Unsupported {
			t.Errorf("%+v: %v", change, err)
		}
	}
	if after, err := os.ReadFile(settingsPath()); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the settings changed: %s %v", after, err)
	}
}
