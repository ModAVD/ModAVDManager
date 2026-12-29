package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/jsonord"
	"modavd/internal/root"
)

const emulatorPrefix = "sdk/emulator/"

// A package without a separate window keeps the classic verification path.
// A standalone window declares its fixed path in the verified main manifest;
// a missing classic file alone never selects the new contract.
func (l layout) checkPackageEmulator(m *jsonord.Obj, files map[string]fileSpec, target Version) error {
	emu := l.pkgAt("sdk/emulator")
	if !root.CurrentPlatform().Windows() {
		return checkEmulator(emu, manifestBuild(m, target), target)
	}
	windowDir := filepath.Join(emu, root.StandaloneWindowDir)
	_, err := os.Lstat(windowDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var window *jsonord.Obj
	if m != nil {
		window = m.Get("window").Obj()
	}
	declared := manifestString(window, "file") == root.StandaloneWindowExe
	if !declared && err != nil {
		return checkEmulator(emu, manifestBuild(m, target), target)
	}
	schema, _ := m.Get("schema").Int()
	if !declared || schema != 1 {
		return badUpdateArchive("更新包的文件清单未登记独立窗口程序").WithOutput(fmt.Sprintf("包里的独立窗口必须在清单里声明：%s", root.StandaloneWindowExe))
	}
	if files == nil {
		// verifyPackage has already checked the complete file tree. When
		// building stage, load the same declaration and recheck its shape.
		files, err = manifestFiles(m)
		if err != nil {
			return err
		}
	}
	entries := make(map[string]fileSpec, len(files))
	classic := false
	for rel, spec := range files {
		key := strings.ToLower(rel)
		if _, dup := entries[key]; dup {
			return badUpdateArchive("更新包的文件清单中有无效条目").WithOutput(fmt.Sprintf("清单里有写错的条目: %q", rel))
		}
		entries[key] = spec
		classic = classic || root.WindowsClassicEmulatorFile(rel)
	}

	windowSpec, ok := entries[emulatorPrefix+root.StandaloneWindowExe]
	size, _ := window.Get("size").Int()
	sum := manifestString(window, "sha256")
	if !ok || size <= 0 || windowSpec.size != size || !strings.EqualFold(windowSpec.sha256, sum) {
		return packageError("包里的独立窗口大小或校验值与清单不一致")
	}
	if _, legacy := entries[emulatorPrefix+root.WindowProgramName]; legacy {
		return packageError("包里不能同时放独立和旧版窗口程序")
	}
	layout := root.WindowLayout{Dir: windowDir, Standalone: true}
	for _, name := range layout.RequiredFiles() {
		if err := l.requireEmulatorEntry(entries, root.StandaloneWindowDir+"/"+name); err != nil {
			return err
		}
	}

	// Keeping any part of the classic engine is not an excuse to accept
	// an incomplete copy of it. A dual-engine package still runs the
	// original classic build/source marker checks.
	if classic {
		if err := checkEmulator(emu, manifestBuild(m, target), target); err != nil {
			return err
		}
	}

	// Every independent-window package carries Next. Its checked marker
	// must agree with the release manifest's declared engine build; an
	// older valid build may be reused, but not a future build.
	for _, name := range append(root.NextEngineKeyFiles(), root.EngineMarkerFile) {
		if err := l.requireEmulatorEntry(entries, root.NextEngineDir+"/"+name); err != nil {
			return err
		}
	}
	marker, err := checkNextEngine(filepath.Join(emu, root.NextEngineDir))
	if err != nil {
		return err
	}
	next := m.Get("engine_next").Obj()
	version, ok := parseRelease(marker.Version)
	build, buildOK := root.ParseEmuBuild(marker.Version)
	if !ok || !buildOK || !build.AtLeast(root.MinEmulatorBuild) || target.Release().Less(version) ||
		marker.Version != manifestString(next, "version") || marker.BaseCommit == "" ||
		!strings.EqualFold(marker.BaseCommit, manifestString(next, "base_commit")) {
		return packageError("包里的新引擎构建与清单不一致")
	}
	if !classic {
		// Disk tools and Next's launch prefetch are shared payload, not a
		// reason to keep the classic engine. They stay in the swap container.
		for _, name := range []string{"qemu-img.exe", "resources/modavd/modavd-prefetch"} {
			if err := l.requireEmulatorEntry(entries, name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l layout) requireEmulatorEntry(entries map[string]fileSpec, name string) error {
	rel := emulatorPrefix + name
	if spec, ok := entries[strings.ToLower(rel)]; ok && spec.size > 0 {
		regular, err := regularPackageFile(l.pkgAt(rel))
		if err != nil {
			return err
		}
		if regular {
			return nil
		}
	}
	return badUpdateArchive("更新包缺少必需的模拟器文件").WithOutput(fmt.Sprintf("包里的 sdk/emulator/%s 不存在或不是普通文件", name))
}

// packageNextOnly is root.NextOnlyPackage's rule applied to a package manifest: the package
// declares schema 1, the standalone window and a Next engine version, lists the Next launcher,
// and lists no classic engine file. A package that merely lacks classic files (a broken one)
// is not next-only; verification refuses it separately.
func packageNextOnly(m *jsonord.Obj, files map[string]fileSpec) bool {
	if m == nil {
		return false
	}
	schema, _ := m.Get("schema").Int()
	if schema != 1 || manifestString(m.Get("window").Obj(), "file") != root.StandaloneWindowExe ||
		manifestString(m.Get("engine_next").Obj(), "version") == "" {
		return false
	}
	launcher := emulatorPrefix + root.NextEngineDir + "/" + root.NextEngineLauncher
	found := false
	for rel := range files {
		if root.WindowsClassicEmulatorFile(rel) {
			return false
		}
		found = found || strings.EqualFold(rel, launcher)
	}
	return found
}

// Use the checked contents for classification, and fail closed if the newer
// manifest or release declarations claim a different payload. Retain the
// existing release-note minimum and also enforce the manifest's minimum if set.
func classicDiskRuntime(path string) bool {
	return path == emulatorPrefix+"libandroid-emu-base-logging.dll" || path == emulatorPrefix+"libabseil_dll.dll"
}

func (u *Updater) packageRetention(declaredNext bool, releaseMin string) (bool, bool, map[string]fileSpec, error) {
	if releaseMin != "" {
		if err := u.minUpdaterCheck(&release{minUpdater: releaseMin}); err != nil {
			return false, false, nil, err
		}
	}
	m, ok, err := loadManifest(u.l.pkgAt(manifestName))
	if err != nil {
		return false, false, nil, err
	}
	if !ok {
		if declaredNext {
			return false, false, nil, packageError("只带新引擎的包必须有有效清单")
		}
		return false, false, nil, nil
	}
	files, err := manifestFiles(m)
	if err != nil {
		return false, false, nil, err
	}
	next := packageNextOnly(m, files)
	if val := m.Get("next_only"); val != nil && val.Kind() != jsonord.Null {
		flag, ok := val.BoolVal()
		if !ok || flag != next {
			return false, false, nil, badUpdateArchive("标注的引擎类型与更新包里的文件不一致").WithOutput("包的 next_only 声明和文件列表不一致")
		}
	}
	explicit, _ := m.Get("next_only").BoolVal()
	if explicit || declaredNext {
		for rel := range files {
			key := strings.ToLower(rel)
			if root.RetainableClassicPath(key) && !classicShared[strings.TrimPrefix(key, emulatorPrefix)] && !(explicit && classicDiskRuntime(key)) {
				return false, false, nil, badUpdateArchive("仅含新引擎的更新包中出现了经典引擎文件").WithOutput(fmt.Sprintf("只带新引擎的包夹带经典引擎文件：%s", rel))
			}
		}
	}
	if declaredNext && !next {
		return false, false, nil, badUpdateArchive("标注的引擎类型与更新包里的文件不一致").WithOutput("发布说明的 next_only 声明和文件列表不一致")
	}
	if val := m.Get("min_updater"); val != nil && val.Kind() != jsonord.Null {
		min, ok := val.Str()
		if _, valid := parseRelease(min); !ok || !valid {
			return false, false, nil, badUpdateArchive("更新包标注的最低更新版本无效").WithOutput("包的 min_updater 不是有效版本")
		}
		if releaseMin != "" {
			a, aOK := ParseVersion(releaseMin)
			b, _ := ParseVersion(min)
			if !aOK || a != b {
				return false, false, nil, badUpdateArchive("更新包与发布说明标注的最低更新版本不同").WithOutput("包和发布说明的 min_updater 不一致")
			}
		}
		if err := u.minUpdaterCheck(&release{minUpdater: min}); err != nil {
			return false, false, nil, err
		}
	}
	return next, explicit, files, nil
}
