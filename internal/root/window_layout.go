package root

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The two supported Windows layouts share the atomic sdk/emulator update
// container. The standalone component does not look in that container's
// classic runtime for its executable or libraries.
const (
	LinuxWindowProgramName = "fishtank"
	WindowProgramName      = "fishtank.exe"
	StandaloneWindowDir    = "window"
	StandaloneWindowExe    = StandaloneWindowDir + "/" + WindowProgramName
	WindowComponentName    = "窗口程序"
)

// WindowLayout is the resolved location of the installed window program.
type WindowLayout struct {
	Dir        string
	Standalone bool
	Linux      bool
}

func (w WindowLayout) Exe() string {
	if w.Linux {
		return filepath.Join(w.Dir, LinuxWindowProgramName)
	}
	return filepath.Join(w.Dir, WindowProgramName)
}

// The legacy check looks for the direct imports, exactly as before. The
// standalone build puts the same DLLs alongside the executable.
var legacyWindowFiles = []string{
	WindowProgramName,
	"libabseil_dll.dll",
	"libandroid-emu-agents.dll",
	"libandroid-emu-base-logging.dll",
	"libandroid-emu-curl.dll",
	"libandroid-emu-metrics.dll",
	"libandroid-emu-protos.dll",
	"liblibprotobuf.dll",
	"MSVCP140.dll",
	"VCRUNTIME140.dll",
	"VCRUNTIME140_1.dll",
	"lib64/qt/lib/Qt6CoreAndroidEmu.dll",
	"lib64/qt/lib/Qt6GuiAndroidEmu.dll",
	"lib64/qt/lib/Qt6NetworkAndroidEmu.dll",
	"lib64/qt/lib/Qt6SvgAndroidEmu.dll",
	"lib64/qt/lib/Qt6SvgWidgetsAndroidEmu.dll",
	"lib64/qt/lib/Qt6WebChannelAndroidEmu.dll",
	"lib64/qt/lib/Qt6WebEngineCoreAndroidEmu.dll",
	"lib64/qt/lib/Qt6WebEngineWidgetsAndroidEmu.dll",
	"lib64/qt/lib/Qt6WebSocketsAndroidEmu.dll",
	"lib64/qt/lib/Qt6WidgetsAndroidEmu.dll",
}

// Core indirect and dynamically loaded runtime files of the standalone
// Windows build. The package's existing file manifest verifies all supplied
// files, including its extra plugins and languages; these are the minimum
// runtime files we also insist were included at all.
var standaloneWindowExtraFiles = []string{
	"Qt6OpenGLAndroidEmu.dll",
	"Qt6PositioningAndroidEmu.dll",
	"Qt6QmlAndroidEmu.dll",
	"Qt6QmlModelsAndroidEmu.dll",
	"Qt6QuickAndroidEmu.dll",
	"Qt6QuickWidgetsAndroidEmu.dll",
	"msvcp140_1.dll",
	"msvcp140_2.dll",
	"lib64/qt/plugins/platforms/qwindowsAndroidEmu.dll",
	"lib64/qt/plugins/iconengines/qsvgiconAndroidEmu.dll",
	"lib64/qt/bin/QtWebEngineProcess.exe",
	"lib64/qt/resources/icudtl.dat",
	"lib64/qt/resources/qtwebengine_devtools_resources.pak",
	"lib64/qt/resources/qtwebengine_resources.pak",
	"lib64/qt/resources/qtwebengine_resources_100p.pak",
	"lib64/qt/resources/qtwebengine_resources_200p.pak",
	"lib64/qt/translations/qtwebengine_locales/en-US.pak",
	"lib64/gles_swiftshader/libEGL.dll",
	"lib64/gles_swiftshader/libGLESv2.dll",
	"lib64/gles_swiftshader/libGLES_CM.dll",
	"lib/ca-bundle.pem",
}

// RequiredFiles returns a fresh list of paths relative to Dir, with the
// executable first. It is shared by the updater and the lightweight checks.
func (w WindowLayout) RequiredFiles() []string {
	if w.Linux {
		return []string{LinuxWindowProgramName, "lib64/libandroid-emu-protos.so",
			"lib64/qt/lib/libQt6WidgetsAndroidEmu.so.6", "lib64/qt/plugins/platforms/libqxcbAndroidEmu.so"}
	}
	out := append([]string(nil), legacyWindowFiles...)
	if w.Standalone {
		for i, rel := range out {
			out[i] = strings.TrimPrefix(rel, "lib64/qt/lib/")
		}
		out = append(out, standaloneWindowExtraFiles...)
	}
	return out
}

// MissingFiles checks presence only, never hashes a large Qt runtime during
// an ordinary status request. The updater verifies hashes before staging.
func (w WindowLayout) MissingFiles() []string {
	var missing []string
	for _, rel := range w.RequiredFiles() {
		path := filepath.Join(w.Dir, filepath.FromSlash(rel))
		if w.Linux && rel == LinuxWindowProgramName {
			if !executableFile(path) {
				missing = append(missing, rel)
			}
		} else if !isFile(path) {
			missing = append(missing, filepath.FromSlash(rel))
		}
	}
	return missing
}

type installedWindowManifest struct {
	Schema     int                   `json:"schema"`
	Version    json.RawMessage       `json:"version"`
	Window     struct{ File string } `json:"window"`
	EngineNext struct {
		Version    string          `json:"version"`
		BaseCommit json.RawMessage `json:"base_commit"`
	} `json:"engine_next"`
	Files map[string]json.RawMessage `json:"files"`
}

func (r *Root) readInstalledWindowManifest(m any) bool {
	b, err := ReadFileShared(r.ManifestPath())
	return err == nil && json.Unmarshal(bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf}), m) == nil
}

// WindowProgramLayout chooses the component's fixed location. An incomplete
// separate component does not borrow the legacy one. Its declaration also
// keeps the choice when the whole directory is missing. A developer SDK's
// own directory wins over the installed package's manifest.
func (r *Root) WindowProgramLayout() WindowLayout {
	// Google's SDK supplies the engine only. Linux never looks there for a window.
	if CurrentPlatform().Linux() {
		return WindowLayout{Dir: filepath.Join(r.Dir, "ui", "fishtank"), Linux: true}
	}
	dir := filepath.Join(r.RuntimeSDK(), "emulator")
	if CurrentPlatform().Windows() {
		standalone := filepath.Join(dir, StandaloneWindowDir)
		_, err := os.Lstat(standalone)
		if !errors.Is(err, fs.ErrNotExist) {
			return WindowLayout{Dir: standalone, Standalone: true}
		}
		if r.LocalSDKRoot() == "" {
			var m struct{ Window struct{ File string } }
			if r.readInstalledWindowManifest(&m) && m.Window.File == StandaloneWindowExe {
				return WindowLayout{Dir: standalone, Standalone: true}
			}
		}
	}
	return WindowLayout{Dir: dir}
}

// WindowsClassicEmulatorFile is whether a manifest path identifies part of
// the classic engine itself, not a file in the common emulator container.
func WindowsClassicEmulatorFile(rel string) bool {
	rel = strings.ToLower(rel)
	return rel == "sdk/emulator/emulator.exe" || rel == "sdk/emulator/source.properties" ||
		rel == "sdk/emulator/qemu" || strings.HasPrefix(rel, "sdk/emulator/qemu/")
}

// NextOnlyPackage identifies a deliberately Next-only installed package for
// diagnostics. Do not infer this from missing classic files: a broken classic
// or dual-engine installation must keep its normal diagnostics.
func (r *Root) NextOnlyPackage() bool {
	_, ok := r.nextOnlyManifest()
	return ok
}

func (r *Root) nextOnlyManifest() (installedWindowManifest, bool) {
	var m installedWindowManifest
	if !CurrentPlatform().Windows() || r.LocalSDKRoot() != "" {
		return m, false
	}
	if !r.readInstalledWindowManifest(&m) || m.Schema != 1 || m.Window.File != StandaloneWindowExe || m.EngineNext.Version == "" {
		return m, false
	}
	launcher := "sdk/emulator/" + NextEngineDir + "/" + NextEngineLauncher
	found := false
	for rel := range m.Files {
		if WindowsClassicEmulatorFile(rel) {
			return m, false
		}
		found = found || strings.EqualFold(rel, launcher)
	}
	return m, found
}

// versionFromNextPackage selects the Next package version without treating
// an ordinary manual overlay of Next onto Classic as a finished update.
func (r *Root) versionFromNextPackage(classic EmuBuild, haveClassic, refreshIDs bool) (v PackageVersion, handled, valid bool) {
	host := CurrentPlatform()
	if host.AppleSilicon() {
		o, _ := r.readPackageManifest()
		if profile, _ := o.Get("profile").Str(); profile == "custom-next" {
			platform, _ := o.Get("platform").Str()
			marker, ok := DarwinNextMarker(r.EngineEmulatorDir())
			build, valid := ParseEmuBuild(marker.Version)
			v, matched := MatchingManifestVersion(o, build)
			return v, true, ok && valid && matched && platform == host.PackageSuffix
		}
	}
	var sdk string
	var proof retainedProof
	if haveClassic {
		if !host.Windows() || r.LocalSDKRoot() != "" {
			return PackageVersion{}, false, false
		}
		sdk = filepath.Join(r.RuntimeSDK(), "emulator")
		var ok bool
		proof, ok = verifyRetainedClassic(sdk, r.ManifestPath(), classic)
		if !ok {
			return PackageVersion{}, false, false
		}
	}
	m, nextOnly := r.nextOnlyManifest()
	if !nextOnly {
		return PackageVersion{}, false, false
	}
	v, valid = r.installedNextVersion(m)
	if valid && refreshIDs && proof.refreshIDs {
		r.refreshRetainedIDs(sdk, proof)
	}
	return v, true, valid
}

// installedNextVersion ties the package version to the installed engine,
// not to missing Classic metadata or the component's own (possibly older) version.
func (r *Root) installedNextVersion(m installedWindowManifest) (PackageVersion, bool) {
	if !r.EmulatorPresentFor(NextEngineName) {
		return PackageVersion{}, false
	}
	var version, baseCommit string
	if json.Unmarshal(m.Version, &version) != nil || json.Unmarshal(m.EngineNext.BaseCommit, &baseCommit) != nil {
		return PackageVersion{}, false
	}
	marker, state := ReadEngineMarker(r.EngineEmulatorDir())
	if state != EngineMarkerOK || marker.Version != m.EngineNext.Version ||
		marker.BaseCommit == "" || !strings.EqualFold(marker.BaseCommit, baseCommit) {
		return PackageVersion{}, false
	}
	engine, engineOK := parseEmuBuildVersion(marker.Version)
	pkg, pkgOK := nextPackageVersion(version)
	// A preview carries the engine that was built for its release.
	return pkg, engineOK && pkgOK && engine.AtLeast(MinEmulatorBuild) && pkg.engineBuild().AtLeast(engine)
}

// DamagedNextVersion is the version a Next-only package's manifest declares when its engine no longer verifies:
// programs or the marker are gone or altered (an antivirus quarantining emulator.exe). ok=false when the engine is
// intact, or when its marker names another build - then someone put a different engine there, and the manifest does
// not describe it. InstalledVersion stays unknown for such a root; only a repair by the updater may rely on this.
func (r *Root) DamagedNextVersion() (PackageVersion, bool) {
	build, haveBuild := r.EmulatorBuild()
	if _, handled, valid := r.versionFromNextPackage(build, haveBuild, false); !handled || valid {
		return PackageVersion{}, false
	}
	m, _ := r.nextOnlyManifest()
	var version, baseCommit string
	if json.Unmarshal(m.Version, &version) != nil || json.Unmarshal(m.EngineNext.BaseCommit, &baseCommit) != nil {
		return PackageVersion{}, false
	}
	marker, state := ReadEngineMarker(r.EngineEmulatorDir())
	if (state == EngineMarkerOK || state == EngineMarkerMismatch) &&
		(marker.Version != m.EngineNext.Version || !strings.EqualFold(marker.BaseCommit, baseCommit)) {
		return PackageVersion{}, false
	}
	return nextPackageVersion(version)
}

// nextPackageVersion reads the version of a Next-only package, which never had a legacy tag.
func nextPackageVersion(text string) (PackageVersion, bool) {
	v, ok := ParseVersion(text)
	return v, ok && !IsLegacyTag(text) && v != PackageVersion{}
}

// PackageListsEmulator reports whether the installed package's manifest lists either Windows engine launcher. It
// identifies a ModAVD root whose emulator files have since gone missing; only a Windows host may act on it.
func (r *Root) PackageListsEmulator() bool {
	var m installedWindowManifest
	if !r.readInstalledWindowManifest(&m) || m.Schema != 1 {
		return false
	}
	for rel := range m.Files {
		if strings.EqualFold(rel, "sdk/emulator/emulator.exe") ||
			strings.EqualFold(rel, "sdk/emulator/"+NextEngineDir+"/"+NextEngineLauncher) {
			return true
		}
	}
	return false
}

// MissingNextFiles are the new engine's programs that are gone from an installed engine, relative to its directory.
// It is empty when the engine is complete, and when it was never installed here (always so on hosts other than
// Windows, which have none of these programs and no Next-only package).
func (r *Root) MissingNextFiles() []string {
	var missing []string
	files := r.NextEngineFiles()
	for _, f := range files {
		if !f.Present {
			missing = append(missing, f.Name)
		}
	}
	if len(missing) == len(files) && !r.NextOnlyPackage() {
		return nil
	}
	return missing
}

// nextWindowStatus is optional because the new engine can run headless.
func (r *Root) nextWindowStatus(w WindowLayout) ComponentStatus {
	return ComponentStatus{ID: "window", Name: WindowComponentName, Optional: true,
		Installed: len(w.MissingFiles()) == 0, LocalSDK: !w.Linux && r.LocalSDKRoot() != ""}
}
