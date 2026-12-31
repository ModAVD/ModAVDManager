//go:build darwin && arm64 && cgo

package update

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/buildinfo"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

func TestMacNativeManifestPermissions(t *testing.T) {
	file := nativeFile{Type: "file", Mode: 0644, SHA256: digestBytes(nil)}
	m := nativeManifest{
		Schema: 1, Format: nativeFormat, Version: "v1.0.0", Build: root.EmuBuild{Major: 1},
		Platform: root.CurrentPlatform().PackageSuffix,
		Units:    []string{"sdk/emulator", "ModAVD.app", "tools", manifestName},
		Files: map[string]nativeFile{
			"sdk/emulator/emulator": file, "ModAVD.app/Contents/Info.plist": file, manifestName: file,
			"tools/alias": {Type: "symlink", Target: "modavd", SHA256: digestBytes([]byte("modavd"))},
		},
	}
	for _, mode := range []uint32{0600, 0644, 0700, 0755, 0555} {
		file.Mode = mode
		m.Files["tools/modavd"] = file
		if _, err := validateNativeManifest(&m); err != nil {
			t.Errorf("mode %#o: %v", mode, err)
		}
	}
	for _, mode := range []uint32{0664, 0646, 0775, 0757, 0777, 04755} {
		file.Mode = mode
		m.Files["tools/modavd"] = file
		_, err := validateNativeManifest(&m)
		if errs.CodeOf(err) != errs.UpdateRejected || !strings.Contains(errs.OutputOf(err), "tools/modavd") {
			t.Errorf("mode %#o: expected rejection for tools/modavd, got %v", mode, err)
		}
	}
}

// Only the main distribution asset and its native transaction manifest are eligible.
func TestMacManagerZIPIsNotADistribution(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	r := &root.Root{Dir: t.TempDir()}
	u := New(r, nil, Options{})
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `[{"tag_name":"v1.0.0","assets":[{"name":"ModAVDManager-1.0.0-macos-arm64.zip","size":10,"browser_download_url":"unused"}]}]`)
	}))
	t.Cleanup(source.Close)
	u.githubAPI = source.URL
	if _, err := u.githubLatest(t.Context()); err == nil || !strings.Contains(err.Error(), "没有本机（macos-arm64）能用的整包") {
		t.Fatalf("wrong asset selection: %v", err)
	}
	archive := filepath.Join(t.TempDir(), "ModAVDManager-1.0.0-macos-arm64.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, name := range []string{"ModAVD.app/Contents/Info.plist", "tools/modavd", "tools/modavd-manager", ".modavd-manager-build.json", "SHA256SUMS.json"} {
		entry, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	local, err := os.CreateTemp(t.TempDir(), "local-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	if err := nativeCopyFile(archive, local, nil); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if bad, err := checkedNativeArchive(t.Context(), local, hashBytes(nil)); err != nil || bad != nil {
		t.Fatalf("wrong digest accepted: %v", err)
	}
	checked, err := checkedNativeArchive(t.Context(), local, hashBytes(content))
	if err != nil || checked == nil || checked.file != local {
		t.Fatalf("local copy was not retained: %v", err)
	}
	if _, err := extractNativePackage(checked, filepath.Join(t.TempDir(), "payload"), "", func() error { return nil }); errs.CodeOf(err) != errs.UpdateRejected || !strings.Contains(err.Error(), "缺少 macOS 更新清单") {
		t.Fatalf("manager-only ZIP not rejected for its missing distribution manifest: %v", err)
	}
}

func TestMacNativeDownloadArchive(t *testing.T) {
	u := New(&root.Root{Dir: t.TempDir()}, nil, Options{})
	if free, err := host.DiskFree(u.Root.Dir); err != nil {
		t.Fatal(err)
	} else if free < nativeMinFreeBytes {
		t.Skipf("native downloads require %d free bytes, have %d", nativeMinFreeBytes, free)
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(name string, content []byte) {
		t.Helper()
		header := &zip.FileHeader{Name: name}
		header.SetMode(0644)
		entry, err := z.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	m := nativeManifest{
		Schema: 1, Format: nativeFormat, Version: "v1.0.0", Build: root.EmuBuild{Major: 1},
		Platform: root.CurrentPlatform().PackageSuffix,
		Units:    []string{"sdk/emulator", "ModAVD.app", "tools", manifestName},
		Files:    map[string]nativeFile{},
	}
	for _, p := range []string{"sdk/emulator/emulator", "ModAVD.app/Contents/Info.plist", "tools/modavd", manifestName} {
		add(p, []byte(p))
		m.Files[p] = nativeFile{Type: "file", Mode: 0644, Size: int64(len(p)), SHA256: digestBytes([]byte(p))}
	}
	manifest, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	add(nativeManifestName, manifest)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(buf.Bytes())
	}))
	defer srv.Close()
	r := &release{source: SourceGitHub, assetName: "test.zip", url: srv.URL, size: int64(buf.Len()), sha256: hashBytes(buf.Bytes())}
	// A same-size cache with the wrong digest must be discarded first.
	if err := os.MkdirAll(u.l.download(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u.l.downloadAt(r.assetName), make([]byte, buf.Len()), 0600); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".part", ""} {
		a, err := u.downloadNativeArchive(t.Context(), r)
		if err != nil {
			t.Fatal(err)
		}
		if a.file.Name() != u.l.downloadAt(r.assetName)+suffix {
			t.Error("expected the verified download or cache handle")
		}
		// The first file has already been renamed from .part. Its open handle
		// must work without reopening that now absent name.
		dst := filepath.Join(t.TempDir(), "payload")
		_, err = extractNativePackage(a, dst, "", func() error { return nil })
		a.file.Close()
		if err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(filepath.Join(dst, "tools", "modavd")); err != nil || string(b) != "tools/modavd" {
			t.Fatalf("extracted %q: %v", b, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if a, err := u.downloadNativeArchive(ctx, r); a != nil || errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("expected canceled verification: %v", err)
	}
	if _, err := os.Stat(u.l.downloadAt(r.assetName)); err != nil {
		t.Fatal(err)
	}
}

// A cached full-package prerequisite is enforced on an existing native stage,
// before any payload verification, installation or consultation of a user account.
func TestMacNativeStagedPrerequisite(t *testing.T) {
	original := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = original })
	buildinfo.Version = "1.0.0"
	t.Setenv("HOME", t.TempDir())
	r := &root.Root{Dir: t.TempDir()}
	u := New(r, nil, Options{})
	if err := os.MkdirAll(filepath.Dir(r.EmulatorExe()), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.EmulatorExe(), []byte("fixture launcher"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(u.nativePayload(), 0755); err != nil {
		t.Fatal(err)
	}
	ns := &nativeState{Format: nativeFormat, Phase: phaseStaged, ManifestSHA256: strings.Repeat("a", 64)}
	ns.Target.Version, ns.Target.Source = "v0.56.0", "local"
	if err := u.writeNativeState(ns); err != nil {
		t.Fatal(err)
	}
	v, _ := ParseVersion(ns.Target.Version)
	u.saveLatestNotes(&release{version: v, minUpdater: "v0.54.0"})
	if err := u.rememberNativeMinimum(v, "v0.54.0"); err != nil {
		t.Fatal(err)
	}
	for _, differentRelease := range []bool{false, true} {
		if differentRelease {
			newer, _ := ParseVersion("v0.57.0")
			u.saveLatestNotes(&release{version: newer})
		}
		for _, install := range []bool{false, true} {
			st, err := u.nativeUpdate(t.Context(), install)
			if errs.CodeOf(err) != errs.NotReady || !strings.Contains(errs.As(err).Advice, "releases/tag/v0.54.0") || !strings.Contains(errs.As(err).Advice, "macOS ARM64") ||
				st.Updated || st.PreparedVersion != ns.Target.Version || !isDir(u.nativePayload()) {
				t.Fatalf("install=%v: %+v %v", install, st, err)
			}
		}
	}
}

// Both slices can pass strict signature validation yet disagree on permissions.
// Build each in its own file so codesign cannot silently sign both at once.
func TestQEMUSlicePermissions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	run := func(t *testing.T, exe string, args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), "/usr/bin/"+exe, args...).CombinedOutput(); err != nil {
			t.Fatal(exe, err, string(out))
		}
	}
	src := write("test.c", "int main(void) { return 0; }")
	plist := write("hv.plist", `<plist version="1.0"><dict><key>com.apple.security.hypervisor</key><true/></dict></plist>`)
	sign := func(arch string, hv bool) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), arch)
		run(t, "cc", "-arch", arch, src, "-o", path)
		args := []string{"--force", "--sign", "-"}
		if hv {
			args = append(args, "--entitlements", plist)
		}
		run(t, "codesign", append(args, path)...)
		return path
	}
	arm, armE := sign("arm64", true), sign("arm64e", true)
	noHV, noHVE := sign("arm64", false), sign("arm64e", false)
	platform := root.CurrentPlatform()
	for _, tc := range []struct{ name, guest, first, second, want string }{
		{"thin", platform.QEMU, arm, "", ""},
		{"missing-windowed", platform.QEMU, noHV, "", "的 arm64 签名缺少虚拟化权限"},
		{"missing-headless", platform.QEMUHeadless, noHV, "", "的 arm64 签名缺少虚拟化权限"},
		{"arm64e-only", platform.QEMU, armE, "", "缺少必需的 arm64 切片"},
		{"both", platform.QEMUHeadless, arm, armE, ""},
		{"missing-arm64", platform.QEMU, noHV, armE, "的 arm64 签名缺少虚拟化权限"},
		{"missing-arm64e", platform.QEMUHeadless, arm, noHVE, "的 arm64e 签名缺少虚拟化权限"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.guest)
			if tc.second == "" {
				if err := os.Link(tc.first, path); err != nil {
					t.Fatal(err)
				}
			} else {
				run(t, "lipo", "-create", tc.first, tc.second, "-output", path)
			}
			run(t, "codesign", "--verify", "--strict", "--all-architectures", path)
			slices, err := arm64Slices(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			err = checkQEMU(path, slices)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || errs.CodeOf(err) != errs.UpdateRejected || !strings.Contains(errs.LogText(err), tc.guest+" "+tc.want) {
				t.Fatalf("want %s %s, got %v", tc.guest, tc.want, err)
			}
		})
	}
}

func TestNextNativeUnits(t *testing.T) {
	file := nativeFile{Type: "file", Mode: 0755, SHA256: digestBytes(nil)}
	m := nativeManifest{Schema: 1, Format: nativeFormat, Version: "v1.1.0", Build: root.EmuBuild{Major: 1},
		Platform: root.CurrentPlatform().PackageSuffix,
		Units:    []string{nativeNext, nativeDisplay, "tools", "ModAVD.app", manifestName},
		Files: map[string]nativeFile{
			nativeNext + "/emulator": file, nativeDisplay + "/Contents/MacOS/NextDisplay": file,
			"tools/modavd": file, "ModAVD.app/Contents/MacOS/ModAVD": file, manifestName: file,
		},
	}
	if _, err := validateNativeManifest(&m); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{nativeClassic, "sdk/platform-tools", "sdk/system-images", "runtime", "avd", "components", nativeNext, "sdk"} {
		wrong := m
		wrong.Units = append(append([]string{}, m.Units...), bad)
		wrong.Files[bad+"/file"] = file
		if _, err := validateNativeManifest(&wrong); err == nil {
			t.Errorf("accepted %s", bad)
		}
		delete(wrong.Files, bad+"/file")
	}
	rootDir := t.TempDir()
	u := New(&root.Root{Dir: rootDir}, nil, Options{})
	if err := u.checkNativeProfile(&m); err == nil {
		t.Fatal("Next installed over Classic")
	}
	for _, unit := range []string{nativeClassic, nativeNext} {
		if err := os.MkdirAll(u.l.at(unit), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := u.checkNativeProfile(&m); err == nil {
		t.Fatal("missing SDK dependency")
	}
	if err := os.WriteFile(u.l.at(nativeClassic+"/qemu-img"), []byte("keep"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := u.checkNativeProfile(&m); err != nil {
		t.Fatal(err)
	}
	if err := u.checkNativeProfile(&nativeManifest{Units: []string{nativeClassic}}); err == nil {
		t.Fatal("Classic over Next SDK tools")
	}
	if err := checkDarwinNext(&m, Version{Major: 1, Minor: 1}, u.l.at); err == nil {
		t.Fatal("incomplete Next accepted")
	}
}

func TestNextNativeBuildStatus(t *testing.T) {
	u := New(&root.Root{Dir: t.TempDir()}, nil, Options{PackagePath: "local.zip"})
	dir := u.Root.EngineEmulatorDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	m := root.EngineMarker{Version: "0.63.1", BaseCommit: root.DarwinNextBase, SHA256: map[string]string{}}
	for name, text := range map[string]string{
		root.EngineProps: "Pkg.Path=modavd;engine-next\nPkg.Revision=" + root.StockPreviewVersion + "\nPkg.BuildId=0.63.1\nModAVD.Build=" + root.DarwinNextBuild + "\n",
		"emulator":       "ANDROID_EMU_SHARE_VID " + root.DarwinNextBuild, "emulator-check": "probe", root.DarwinNextQEMU: "qemu",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
		m.SHA256[name] = digestBytes([]byte(text))
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, root.EngineMarkerFile), data, 0600); err != nil {
		t.Fatal(err)
	}
	if got := u.status().CurrentBuild; got != m.Version {
		t.Fatalf("Next build = %q, want %q", got, m.Version)
	}
	if err := os.Remove(filepath.Join(dir, "emulator-check")); err != nil {
		t.Fatal(err)
	}
	if got := u.status().CurrentBuild; got != "" {
		t.Fatalf("incomplete Next reported %q", got)
	}
}

func TestNextNativeRecoveryProfile(t *testing.T) {
	dir := t.TempDir()
	u := New(&root.Root{Dir: dir}, nil, Options{})
	if err := os.MkdirAll(u.l.dir(), 0700); err != nil {
		t.Fatal(err)
	}
	st := &nativeState{Format: nativeFormat, Phase: phaseSwapping, ManifestSHA256: strings.Repeat("1", 64)}
	st.Target.Version = "v1.1.0"
	for _, name := range []string{nativeNext, nativeDisplay, "tools", "ModAVD.app", manifestName, "extras"} {
		st.Units = append(st.Units, nativeUnit{Path: name, Step: "pending"})
	}
	if err := u.writeNativeState(st); err != nil {
		t.Fatal(err)
	}
	if _, err := u.readNativeState(); err != nil {
		t.Fatal(err)
	}
	st.Units[0].Path = nativeClassic
	if err := u.writeNativeState(st); err != nil {
		t.Fatal(err)
	}
	if _, err := u.readNativeState(); err == nil {
		t.Fatal("recovered mixed profile")
	}
}
