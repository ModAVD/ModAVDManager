package root

// Per-engine components and the new engine's self-built marker (ENGINE-DESIGN §4 B3).
//
// Components() stays the classic engine's list, byte for byte: AUTO-MAS and the
// external tools that read a root see exactly what they saw before. The new
// engine's list is EngineComponents, asked for by an instance that runs it, and
// its Google image (API 37) is what Windows components fetch now uses (§7.12 / §7.16).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"modavd/internal/errs"
	"modavd/internal/kernelsu"
	"modavd/internal/playstore"
)

// Engine names as mas-avd.json writes them (engine.Kind's values). root cannot
// import engine (engine imports root), so they are repeated here; the engine
// package and its tests are the source of truth.
const (
	ClassicEngineName = "classic"
	NextEngineName    = "next"
)

// The new engine's own directory under <sdk>\emulator (ENGINE-DESIGN §7.2) and
// the marker its build script writes there. The executables are laid out as the
// real package has them: the launcher at the top, qemu under bin\.
const (
	StockPreviewVersion = "37.1.11"
	StockPreviewBuild   = "17204250"
	StockPreviewPackage = "emulators;" + StockPreviewBuild
	NextEngineDir       = "engine-next"
	EngineMarkerFile    = "modavd-engine.json"
	EngineProps         = "source.properties"
	NextEngineLauncher  = "emulator.exe"
	NextEngineCheck     = "emulator-check.exe"
	NextEngineQemuDir   = "bin"
	NextEngineQemu      = "qemu-system-x86_64.exe"
	// NextEngineQemuRel is qemu relative to the engine directory, "/"-separated
	// as marker keys are.
	NextEngineQemuRel = NextEngineQemuDir + "/" + NextEngineQemu
)

// NextSystemImageName is the new engine's system image, as check and status
// show it. The API 37 image's own source.properties says Pkg.Revision=7 even
// though the archive is r08: it is recognised by the download's coordinates and
// hash, never by that revision.
const NextSystemImageName = "系统镜像 Android 37.0 Google Play x86_64"

// NextSystemImageTarget is the image's directory under <sdk>.
func NextSystemImageTarget() string {
	return filepath.Join("system-images", "android-37.0", "google_apis_playstore", "x86_64")
}

// NextSystemImageComponent is the API 37 system image: the facts in the task
// (ModAVD/ModAVD#576), with the archive's size and both hashes, the unpacked
// size the maintainers counted, and per-file pins.
//
// Complete runs on every fetch, including its "already installed" check, so
// KeyHashes holds only the two small files. Install checks UnpackedHashes
// after extraction. A moved Next instance also checks the encryptionkey.img
// pin before reconnecting its overlay. Status never hashes the big files.
//
// Version is 7, what the r08 archive's source.properties says. With KeyHashes
// pinned, Complete also requires exactly one Pkg.Revision line equal to it;
// that file and Version have to stay in step.
func NextSystemImageComponent() SDKComponent {
	p := playstore.NextProfile()
	return SDKComponent{
		ID: "system-image", Name: NextSystemImageName,
		FetchName: "系统镜像（Android 37.0 Google Play x86_64）", Version: p.Revision,
		Target: NextSystemImageTarget(), StatusFiles: systemImageFiles(),
		URL: p.ImageURL, ZipName: p.ZipName,
		Size:        p.ImageSize,
		SHA1:        p.ImageSHA1,
		SHA256:      "3886378ca65f04cf2b05bd0e53fb83b74ae0aa674e7da612c21461136051e926",
		ArchiveRoot: "x86_64", KeyFiles: systemImageFiles(),
		// The small files Complete may hash on every fetch.
		KeyHashes: map[string]string{
			"kernel-ranchu": "b044f78db74915d62f87d70824538e6061c923883c808af88b905af41cee12be",
			"ramdisk.img":   "0f2e694d5a46e4dd8cd92a62bbfb7f1c4de454348fac21104a6c7e140ed989a7",
		},
		// All entries of the r08 archive unpack to this; counted by the maintainers, not estimated.
		ExtractedBytes: 2841942515,
		Properties:     "Pkg.Revision=7\n",
		// Checked after unpacking (components.install), never by Complete.
		UnpackedHashes: map[string]string{
			"encryptionkey.img": "522bd0b6a2c92e37de465059bb9487bb9597a9aae032b469a8ebe0b38146d8c3",
			"system.img":        "11efb3b1510ec16445a41366d539541ac830c14ba3e7f7d44926370e3c02ec62",
			"vendor.img":        "c48efbd2497b0915563f651da0dbe71df8932eea4810f84a207d2678c0c173a8",
			"kernel-ranchu":     "b044f78db74915d62f87d70824538e6061c923883c808af88b905af41cee12be",
			"ramdisk.img":       "0f2e694d5a46e4dd8cd92a62bbfb7f1c4de454348fac21104a6c7e140ed989a7",
			"source.properties": "f22134fe8689fec1ffa4559e13913a98fe664fcf2a091267be9f20a7b9a78068",
		},
	}
}

// NextKernelSUStatus describes the bundled files even before the Google image
// is installed. The launch separately selects the profile by the image's KMI.
func (r *Root) NextKernelSUStatus() ComponentStatus {
	c := ComponentStatus{ID: "kernelsu-next", Name: "KernelSU", Optional: true}
	p := kernelsu.WindowsX64API37Profile
	dir := p.NextDir(r.NextGuestDir())
	for _, f := range p.Files {
		if f.IsManager {
			continue
		}
		if _, err := p.ReadVerified(dir, f.Name); err != nil {
			return c
		}
	}
	c.Version, c.Installed = p.Version, true
	return c
}

// NextComponents is the new engine's Google component table: the same
// platform-tools as the classic engine, then the API 37 system image. The
// engine itself is shipped in the ModAVD package and is not in this table.
func NextComponents() []SDKComponent {
	return []SDKComponent{platformToolsComponent(), NextSystemImageComponent()}
}

// EngineComponents is Components for one engine. "" and "classic" are exactly
// Components(); "next" is the new engine's list; an unknown engine has none
// (its instances are refused before this is asked).
func (r *Root) EngineComponents(kind string) []ComponentStatus {
	switch kind {
	case "", ClassicEngineName:
		return r.Components()
	case NextEngineName:
		if CurrentPlatform().SDKEngine() == NextEngineName {
			return r.Components()
		}
		return r.nextComponents()
	}
	return nil
}

// nextComponents is Components for the new engine: the same rows, with the
// new engine's launcher and the API 37 image.
func (r *Root) nextComponents() []ComponentStatus {
	sdk := r.RuntimeSDK()
	local := r.LocalSDKRoot() != ""
	google := map[string]SDKComponent{}
	for _, c := range NextComponents() {
		google[c.ID] = c
	}
	sdkItem := func(id string) ComponentStatus {
		c := google[id]
		dir := c.Dir(sdk)
		installed := c.Present(dir)
		version := ""
		if installed {
			version = readProperties(filepath.Join(dir, "source.properties"))["Pkg.Revision"]
		}
		return ComponentStatus{ID: id, Name: c.Name, Version: version, Installed: installed, LocalSDK: local}
	}
	emulator := ComponentStatus{ID: "emulator", Name: EmulatorName, LocalSDK: local}
	// The file set decides installed: a marker that is missing or bad is the
	// emulator item's own failure (it says why), not a missing emulator.
	if r.EmulatorPresentFor(NextEngineName) {
		emulator.Installed = true
		emulator.Version = r.EmulatorVersionFor(NextEngineName)
	}
	if ok, _ := r.EmulatorSelfBuiltFor(NextEngineName); ok {
		emulator.Build = r.VersionTextFor(NextEngineName)
		b, _ := r.EmulatorBuildFor(NextEngineName)
		emulator.Installed = b.AtLeast(MinEmulatorBuild)
	}
	launcher := r.launcherStatus()
	out := []ComponentStatus{
		sdkItem("platform-tools"),
		emulator,
		sdkItem("system-image"),
		r.NextKernelSUStatus(),
		launcher,
		{ID: "ime", Name: ImeName, Installed: isFile(r.ImeAPK()), Optional: true},
		{ID: "installer", Name: InstallerName, Installed: isFile(r.InstallerAPK()), Optional: true},
	}
	if CurrentPlatform().Windows() {
		if w := r.WindowProgramLayout(); w.Standalone || isFile(w.Exe()) {
			out = append(out, r.nextWindowStatus(w))
		}
	}
	return out
}

// MissingFor is Missing for one engine. For the classic engine it is exactly
// Missing().
func (r *Root) MissingFor(kind string) []string {
	if kind == "" || kind == ClassicEngineName {
		return r.Missing()
	}
	var missing []string
	for _, c := range r.EngineComponents(kind) {
		if !c.Optional && !c.Installed {
			missing = append(missing, c.Name)
		}
	}
	return missing
}

// Advice for a new-engine root whose components are missing. The image comes
// from components fetch --engine next (§7.16); the engine itself only from the
// package.
const (
	NextFetchComponentsAdvice = "在管理器的「组件」里点「下载组件」，或运行 tools\\modavd.exe components fetch --engine next；" +
		"它会先显示《Android 软件开发套件许可协议》，输入 y 同意后从官方渠道下载 Android 37.0 Google Play 系统镜像（约 2.2 GB，中断了再运行会接着下），完成后再检查一次"
	NextPackageAdvice = "新引擎随 ModAVD 发布包一起提供，不单独下载：请从 https://github.com/ModAVD/ModAVD/releases 重新下载并完整解压发布包，" +
		"或更新到带新引擎的版本"
)

// NextRepairAdvice is for an installed new engine that lost some of its files.
const NextRepairAdvice = "文件可能被杀毒软件隔离了。请在管理器「设置」里更新 ModAVD，缺少的文件会一并补齐，已经是最新版也会重新安装；" +
	"如果补齐后又消失，请查看杀毒软件的隔离记录"

// ClassicImageMissing is what a root with a classic instance is told when its
// Android 14 image is gone. The image is no longer downloaded, so there is no
// fetch advice to add.
const ClassicImageMissing = "安卓 14 镜像缺失，已不再提供下载"

// ClassicImageDownloadRetired refuses an entry point that would still download
// the Android 14 image or the Play Store files taken from it.
const ClassicImageDownloadRetired = "安卓 14 镜像和商店组件已不再提供下载"

// MissingErrorFor is MissingError for one engine. For the classic engine it is
// exactly MissingError(), except that a missing Android 14 image says the image
// is no longer downloaded instead of offering a fetch.
func (r *Root) MissingErrorFor(kind string, missing []string) *errs.Error {
	if CurrentPlatform().SDKEngine() == NextEngineName {
		return r.MissingError(missing)
	}
	if kind != NextEngineName {
		if len(missing) == 0 {
			missing = r.MissingFor(kind)
		}
		// Only Windows retired the Android 14 download; other hosts keep their own image advice.
		if CurrentPlatform().Windows() && containsString(missing, SystemImageName) {
			return errs.New(errs.NotReady, ClassicImageMissing)
		}
		return r.MissingError(missing)
	}
	if len(missing) == 0 {
		missing = r.MissingFor(kind)
	}
	if len(missing) == 0 {
		return errs.New(errs.NotReady, "这个目录里的组件不全").WithAdvice(NextFetchComponentsAdvice)
	}
	var advice []string
	reason := "这个目录里缺少：" + strings.Join(missing, "、")
	if containsString(missing, EmulatorName) {
		if len(r.MissingNextFiles()) > 0 {
			advice = append(advice, NextRepairAdvice)
		} else {
			advice = append(advice, NextPackageAdvice)
		}
		// A marker that is missing or bad is why the engine is not usable:
		// say that, not "the emulator is missing" (it is there). With the
		// engine's files gone, the missing emulator is the real problem.
		if r.EmulatorPresentFor(NextEngineName) {
			if _, state := ReadEngineMarker(r.EngineEmulatorDir()); state != EngineMarkerOK {
				reason = state.CheckProblem()
				var others []string
				for _, name := range missing {
					if name != EmulatorName {
						others = append(others, name)
					}
				}
				if len(others) > 0 {
					reason += "；另外缺少：" + strings.Join(others, "、")
				}
			}
		}
	}
	if containsFunc(missing, func(name string) bool { return name != EmulatorName }) {
		advice = append(advice, NextFetchComponentsAdvice)
	}
	e := errs.New(errs.NotReady, reason).WithAdvice(strings.Join(advice, "；"))
	// Which part is missing, for callers that offer the fetch only for the
	// image and the package update only for the engine (the manager's page).
	if ids := r.missingComponentIDs(kind, missing); len(ids) > 0 {
		return errs.WithDetail(e, errs.MissingComponents, strings.Join(ids, ","))
	}
	return e
}

// missingComponentIDs is the IDs (system-image, emulator …) of the components
// named in missing, in the engine's table order.
func (r *Root) missingComponentIDs(kind string, missing []string) []string {
	var ids []string
	for _, c := range r.EngineComponents(kind) {
		if containsString(missing, c.Name) {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func containsFunc(list []string, f func(string) bool) bool {
	for _, v := range list {
		if f(v) {
			return true
		}
	}
	return false
}

// ---- the new engine's files and versions --------------------------------------------------------------

// LinuxGuestDir is part of the existing Linux updater's ui/flutter unit.
// External SDKs and user files remain outside the package inventory.
const LinuxGuestDir = "ui/flutter/data/engine-next"

// EngineEmulatorDir keeps the two sealed Mac program trees as siblings.
func (r *Root) EngineEmulatorDir() string {
	return filepath.Join(r.nextParentDir(), NextEngineDir)
}

// EmulatorLauncherPresent reports whether sdk has either engine's launcher:
// the classic one, or (on Windows) the new engine's under engine-next. Callers
// that only need "this is a ModAVD root" use it instead of naming one engine.
func EmulatorLauncherPresent(sdk string) bool {
	if isFile(filepath.Join(sdk, "emulator", CurrentPlatform().Emulator)) {
		return true
	}
	if NativeDarwin {
		return isFile(filepath.Join(sdk, NextEngineDir, "emulator"))
	}
	return CurrentPlatform().Windows() && isFile(filepath.Join(sdk, "emulator", NextEngineDir, NextEngineLauncher))
}

// nextKeyFiles are the new engine's key files, relative to its directory: the
// launcher and the acceleration probe at the top, and the main program (qemu)
// under bin\ (ENGINE-DESIGN §2.4). It has no headless qemu.
func nextKeyFiles() []string {
	return []string{NextEngineLauncher, NextEngineCheck, NextEngineQemuRel}
}

// NextEngineKeyFiles is nextKeyFiles for callers outside root (the update
// package's check of a package that carries the new engine): the same list, not
// another copy of the file names.
func NextEngineKeyFiles() []string { return nextKeyFiles() }

// NextEngineFile is one of the new engine's programs and whether it is there.
type NextEngineFile struct {
	Name    string // relative to the engine directory, "/"-separated
	Present bool
}

// NextEngineFiles lists the new engine's own programs - launcher, qemu,
// acceleration probe - in the order status shows them.
func (r *Root) NextEngineFiles() []NextEngineFile {
	dir := r.EngineEmulatorDir()
	names := []string{NextEngineLauncher, NextEngineQemuRel, NextEngineCheck}
	out := make([]NextEngineFile, len(names))
	for i, name := range names {
		out[i] = NextEngineFile{Name: name, Present: isFile(filepath.Join(dir, filepath.FromSlash(name)))}
	}
	return out
}

// LinuxPreviewReady checks the dedicated preview package. The SDK's
// emulator is a dependency and must never be used as the Next launcher.
func (r *Root) LinuxPreviewReady() bool {
	if !CurrentPlatform().Linux() || !r.EmulatorPresentFor(NextEngineName) {
		return false
	}
	props := readProperties(filepath.Join(r.EngineEmulatorDir(), EngineProps))
	return props["Pkg.Path"] == StockPreviewPackage && props["Pkg.Revision"] == StockPreviewVersion
}

// EmulatorPresentFor is EmulatorPresent for one engine. For the classic engine
// it is exactly EmulatorPresent().
func (r *Root) EmulatorPresentFor(kind string) bool {
	if kind == "" || kind == ClassicEngineName {
		return r.EmulatorPresent()
	}
	if kind != NextEngineName {
		return false
	}
	if p := CurrentPlatform(); p.SDKEngine() == NextEngineName {
		for _, rel := range []string{p.Emulator, "emulator-check", filepath.Join(NextEngineQemuDir, p.QEMU)} {
			if !executableFile(filepath.Join(r.EngineEmulatorDir(), rel)) {
				return false
			}
		}
		return true
	}
	return allFiles(r.EngineEmulatorDir(), nextKeyFiles())
}

// EmulatorVersionFor is EmulatorVersion for one engine: the engine's own
// source.properties Pkg.Revision.
func (r *Root) EmulatorVersionFor(kind string) string {
	if kind == "" || kind == ClassicEngineName {
		return r.EmulatorVersion()
	}
	if kind != NextEngineName {
		return ""
	}
	return readProperties(filepath.Join(r.EngineEmulatorDir(), EngineProps))["Pkg.Revision"]
}

// EmulatorBuildFor is EmulatorBuild for one engine. The new engine's marker
// names the ModAVD version it was built as; without a marker its
// source.properties Pkg.BuildId is used, as for the classic engine.
func (r *Root) EmulatorBuildFor(kind string) (EmuBuild, bool) {
	if kind == "" || kind == ClassicEngineName {
		return r.EmulatorBuild()
	}
	if kind != NextEngineName {
		return EmuBuild{}, false
	}
	if m, state := ReadEngineMarker(r.EngineEmulatorDir()); state == EngineMarkerOK {
		if b, ok := ParseEmuBuild(m.Version); ok {
			return b, true
		}
	}
	return ParseEmuBuild(readProperties(filepath.Join(r.EngineEmulatorDir(), EngineProps))["Pkg.BuildId"])
}

// VersionTextFor is VersionText for one engine: the ModAVD version for people.
func (r *Root) VersionTextFor(kind string) string {
	if kind == "" || kind == ClassicEngineName {
		if r.NextOnlyPackage() {
			// A retained Classic engine is its own older build, not the package's
			// version. Keep the legacy component display for normal dual packages.
			if b, ok := r.EmulatorBuild(); ok {
				return b.VersionText()
			}
			return ""
		}
		return r.VersionText()
	}
	if kind != NextEngineName {
		return ""
	}
	if m, state := ReadEngineMarker(r.EngineEmulatorDir()); state == EngineMarkerOK {
		if b, ok := ParseEmuBuild(m.Version); ok {
			return b.VersionText()
		}
	}
	if b, ok := r.EmulatorBuildFor(NextEngineName); ok {
		return b.VersionText()
	}
	return ""
}

// NextBalloonSupported requires the Win32 reporting implementation, not just
// the upstream QEMU property (which can still fail with no madvise). A release
// can reuse an older engine, so check the marked binary, not a version floor.
func (r *Root) NextBalloonSupported() bool {
	const mark = "modavd:win32-balloon-report-v1"
	if !CurrentPlatform().Windows() {
		return false
	}
	dir := r.EngineEmulatorDir()
	m, state := ReadEngineMarker(dir)
	return state == EngineMarkerOK && hasBinaryMark(filepath.Join(dir, NextEngineQemuDir, NextEngineQemu),
		mark, m.SHA256[NextEngineQemuRel])
}

// EngineSelfBuiltState says why the new engine does or does not count as our
// own build. The classic engine keeps its own mark scan (EmulatorSelfBuilt).
type EngineSelfBuiltState string

const (
	EngineMarkerOK       EngineSelfBuiltState = "ok"       // marker there, readable, every hash matches
	EngineMarkerMissing  EngineSelfBuiltState = "missing"  // no modavd-engine.json
	EngineMarkerInvalid  EngineSelfBuiltState = "invalid"  // unreadable, not JSON, or not the expected shape
	EngineMarkerMismatch EngineSelfBuiltState = "mismatch" // a recorded SHA-256 does not match the file
)

// Problem is what a person is told about a state that is not OK, "" for OK.
func (s EngineSelfBuiltState) Problem() string {
	switch s {
	case EngineMarkerOK:
		return ""
	case EngineMarkerMissing:
		return "标记文件 " + EngineMarkerFile + " 不在"
	case EngineMarkerInvalid:
		return "标记文件 " + EngineMarkerFile + " 读不出来或内容不对"
	case EngineMarkerMismatch:
		return "标记文件 " + EngineMarkerFile + " 里记的 SHA-256 和实际文件不一致"
	}
	return "标记文件 " + EngineMarkerFile + " 不明"
}

// CheckProblem is Problem for the boot and create checks: it also says what
// the state means, so a marker problem is not reported as a missing emulator.
func (s EngineSelfBuiltState) CheckProblem() string {
	switch s {
	case EngineMarkerMissing:
		return "新引擎目录里没有自编标记，这不是 ModAVD 自己编的新引擎，或者包不完整"
	case EngineMarkerInvalid:
		return "新引擎的自编标记读不出来或内容不对，这不是 ModAVD 自己编的新引擎，或者包不完整"
	case EngineMarkerMismatch:
		return "新引擎的自编标记和目录里的文件不一致，这不是 ModAVD 自己编的新引擎，或者包被改过"
	}
	return s.Problem()
}

// EngineMarker is modavd-engine.json: the build script records which ModAVD
// version it built, the base commit and the SHA-256 of the programs it put in
// the new engine's directory. That is the new engine's self-built test: the
// classic one scans the headless qemu for a string, and the new engine has no
// headless qemu.
type EngineMarker struct {
	Version    string            `json:"version"`     // ModAVD version, "0.50.1"
	BaseCommit string            `json:"base_commit"` // the commit it was built from
	SHA256     map[string]string `json:"sha256"`      // path relative to the engine directory, "/"-separated -> lower hex
}

// validEngineMarkerKey reports whether name is a relative path inside the
// engine directory: "/"-separated, every segment non-empty and not "." or "..",
// not absolute, and no backslash, drive letter or colon.
func validEngineMarkerKey(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, `\:`) {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// ReadEngineMarker reads dir's marker and checks it against the files there:
// it must parse, name the launcher and qemu (NextEngineQemuRel), every key must
// be a relative path inside the engine directory, and every recorded hash must
// match the file. A missing marker, a broken or old-format one and a recorded
// file that is gone or does not match are told apart.
func ReadEngineMarker(dir string) (EngineMarker, EngineSelfBuiltState) {
	if NativeDarwin {
		if _, err := os.Lstat(filepath.Join(dir, EngineMarkerFile)); os.IsNotExist(err) {
			return EngineMarker{}, EngineMarkerMissing
		}
		if m, ok := DarwinNextMarker(dir); ok {
			return m, EngineMarkerOK
		}
	}
	data, err := ReadFileShared(filepath.Join(dir, EngineMarkerFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return EngineMarker{}, EngineMarkerMissing
		}
		return EngineMarker{}, EngineMarkerInvalid
	}
	var m EngineMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return EngineMarker{}, EngineMarkerInvalid
	}
	m.Version = strings.TrimSpace(m.Version)
	if m.Version == "" || len(m.SHA256) == 0 {
		return m, EngineMarkerInvalid
	}
	for _, required := range []string{NextEngineLauncher, NextEngineQemuRel} {
		if _, ok := m.SHA256[required]; !ok {
			return m, EngineMarkerInvalid
		}
	}
	for name, want := range m.SHA256 {
		if !validEngineMarkerKey(name) {
			return m, EngineMarkerInvalid
		}
		if len(want) != 64 {
			return m, EngineMarkerInvalid
		}
		if _, err := hex.DecodeString(want); err != nil {
			return m, EngineMarkerInvalid
		}
	}
	// Hashing the engine's programs is expensive and this is asked several
	// times per check: remember the answer for these exact files.
	key, cacheable := engineMarkerKey(dir, data, m)
	if cacheable {
		if v, ok := engineMarkerStates.Load(key); ok {
			return m, v.(EngineSelfBuiltState)
		}
	}
	for name, want := range m.SHA256 {
		got, err := fileSHA256(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || !strings.EqualFold(got, want) {
			if cacheable {
				engineMarkerStates.Store(key, EngineMarkerMismatch)
			}
			return m, EngineMarkerMismatch
		}
	}
	if cacheable {
		engineMarkerStates.Store(key, EngineMarkerOK)
	}
	return m, EngineMarkerOK
}

// engineMarkerStates: (directory, marker content, and every file it names:
// path, mtime, size) -> state. A replaced engine or marker is checked again; a
// cached answer skips hashing hundreds of MB.
var engineMarkerStates sync.Map

// engineMarkerKey is the cache key of m in dir, ok=false when a file cannot be
// stat'ed (then nothing is cached). The marker's own bytes are part of the key,
// not only its mtime and size: Windows file times tick at about 15.6 ms, so a
// marker rewritten right after another one can carry both the same mtime and
// the same size, and a stale answer would hide the new content.
func engineMarkerKey(dir string, marker []byte, m EngineMarker) (string, bool) {
	names := make([]string, 0, len(m.SHA256)+1)
	names = append(names, EngineMarkerFile)
	for name := range m.SHA256 {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString(strings.ToLower(filepath.Clean(dir)))
	markerSum := sha256.Sum256(marker)
	fmt.Fprintf(&b, "|%s|%x", strings.ToLower(EngineMarkerFile), markerSum)
	for _, name := range names {
		fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return "", false
		}
		fmt.Fprintf(&b, "|%s|%d|%d", strings.ToLower(name), fi.ModTime().UnixNano(), fi.Size())
	}
	return b.String(), true
}

// EmulatorSelfBuiltFor is EmulatorSelfBuilt for one engine (the ModAVD build of
// the emulator itself, not Google's). The second result says why not, for the
// new engine; the classic engine keeps its existing message ("") and its mark
// scan.
func (r *Root) EmulatorSelfBuiltFor(kind string) (bool, string) {
	if kind == "" || kind == ClassicEngineName {
		return r.EmulatorSelfBuilt(), ""
	}
	if kind != NextEngineName {
		return false, ""
	}
	if !r.EmulatorPresentFor(NextEngineName) {
		return false, ""
	}
	_, state := ReadEngineMarker(r.EngineEmulatorDir())
	return state == EngineMarkerOK, state.CheckProblem()
}
