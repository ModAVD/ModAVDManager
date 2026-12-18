package update

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// This is an updater receipt, not part of a publisher's manifest or archive.
const retainedClassicFile = ".modavd-retained-classic.json"

//go:embed retained_classic_paths.txt
var retainedClassicPaths string

var classicShared = map[string]bool{
	"libglib2_windows_msvc-x86_64.dll": true, "concrt140.dll": true,
	"msvcp140.dll": true, "msvcp140_1.dll": true, "msvcp140_2.dll": true,
	"msvcp140_atomic_wait.dll": true, "msvcp140_codecvt_ids.dll": true,
	"vccorlib140.dll": true, "vcruntime140.dll": true, "vcruntime140_1.dll": true,
	"vcruntime140_threads.dll": true,
}

var retainedClassicAllowed = func() map[string]bool {
	paths := map[string]bool{}
	for _, rel := range strings.Split(retainedClassicPaths, "\n") {
		if rel = strings.TrimSpace(rel); rel != "" && !strings.HasPrefix(rel, "#") {
			paths[emulatorPrefix+rel] = true
		}
	}
	return paths
}()

// Called with the existing start/create locks held. A missing or unreadable
// registration/config is not permission to discard an installed Classic.
func (u *Updater) needsRetainedClassic() bool {
	meta, err := u.Root.ReadMetadata()
	if err != nil {
		return true
	}
	m := meta.Obj().Get("instances")
	if m != nil && m.Kind() != jsonord.Object {
		return true
	}
	for _, key := range m.Obj().Keys() {
		entry := m.Obj().Get(key)
		stateVal := entry.Obj().Get("creationState")
		state, stateOK := stateVal.Str()
		if entry.Kind() != jsonord.Object || (stateVal.Kind() != jsonord.Null && !stateOK) || state == "creating" {
			return true
		}
	}
	home := u.Root.AvdHome()
	st, err := os.Lstat(home)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil || !st.IsDir() || isReparsePoint(st) {
		return true
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		return true
	}
	instances, err := avd.List(u.Root)
	if err != nil {
		return true
	}
	confirmed := map[string]bool{}
	for _, in := range instances {
		if in.Engine != engine.Next || !configNamesNext(in.Config) {
			return true
		}
		if _, err := retainedPath(home, in.Name+".avd/config.ini", false); err != nil {
			return true
		}
		regPath, err := retainedPath(home, in.Name+".ini", false)
		if err != nil {
			return true
		}
		reg, err := avd.ReadIni(regPath)
		if err != nil {
			return true
		}
		want := filepath.Join(root.AvdDir, in.Name+".avd")
		relPath, absolutePath := reg.Value("path.rel"), reg.Value("path")
		if relPath == "" && absolutePath == "" ||
			(relPath != "" && !strings.EqualFold(filepath.Clean(filepath.FromSlash(relPath)), want)) ||
			(absolutePath != "" && !strings.EqualFold(filepath.Clean(filepath.FromSlash(absolutePath)), in.Dir)) {
			return true
		}
		confirmed[in.Name+".ini"], confirmed[in.Name+".avd"] = true, true
	}
	for _, e := range entries {
		name := strings.ToLower(e.Name())
		if strings.HasPrefix(name, "mas_") && (strings.HasSuffix(name, ".avd") || strings.HasSuffix(name, ".ini")) && !confirmed[name] {
			return true
		}
	}
	return false
}

// retainedPath validates ordinary files/directories from a controlled SDK
// base; it does not follow a linked file or a directory redirect in the tree.
func retainedPath(base, rel string, missingOK bool) (string, error) {
	path := base
	if fi, err := os.Lstat(path); err != nil || !fi.IsDir() || isReparsePoint(fi) {
		return "", fmt.Errorf("invalid SDK directory")
	}
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		path = filepath.Join(path, part)
		fi, err := os.Lstat(path)
		if missingOK && errors.Is(err, os.ErrNotExist) {
			return filepath.Join(base, filepath.FromSlash(rel)), nil
		}
		if err != nil {
			return "", err
		}
		if isReparsePoint(fi) || (i == len(parts)-1 && !fi.Mode().IsRegular()) || (i != len(parts)-1 && !fi.IsDir()) {
			return "", fmt.Errorf("non-ordinary SDK entry")
		}
	}
	return path, nil
}

func (u *Updater) retainClassic(ctx context.Context, incoming map[string]fileSpec) (release func(), err error) {
	l := u.l
	// No source engine to preserve in an already valid Next-only root. The
	// missing-ledger case is allowed only if no Classic sentinels are present.
	fi, statErr := os.Lstat(l.at(manifestName))
	if statErr != nil || !fi.Mode().IsRegular() || isReparsePoint(fi) {
		return nil, errs.New(errs.NotReady, "无法确认已安装经典引擎的原始清单；未更改原安装")
	}
	donor, ok, err := loadManifest(l.at(manifestName))
	if err != nil || !ok {
		return nil, errs.New(errs.NotReady, "无法确认已安装经典引擎的原始清单；未更改原安装")
	}
	old, err := manifestFiles(donor)
	if err != nil {
		return nil, err
	}
	if packageNextOnly(donor, old) {
		currentManifestSHA, err := hashFile(l.at(manifestName))
		if err != nil {
			return nil, err
		}
		ledger := filepath.Join(l.emulator(), retainedClassicFile)
		fi, err := os.Lstat(ledger)
		if errors.Is(err, os.ErrNotExist) {
			for _, rel := range []string{"emulator.exe", "source.properties", "qemu"} {
				if _, e := os.Lstat(filepath.Join(l.emulator(), rel)); !errors.Is(e, os.ErrNotExist) {
					return nil, errs.New(errs.NotReady, "经典引擎没有可核验的保留记录；未更改原安装")
				}
			}
			return func() {}, nil
		}
		if err != nil || !fi.Mode().IsRegular() || isReparsePoint(fi) || fi.Size() > 256<<10 {
			return nil, errs.New(errs.NotReady, "经典引擎保留记录无法安全读取")
		}
		donor, ok, err = loadManifest(ledger)
		if err != nil || !ok {
			return nil, errs.New(errs.NotReady, "经典引擎保留记录不可读")
		}
		old, err = manifestFiles(donor)
		if err != nil {
			return nil, err
		}
		schema, _ := donor.Get("schema").Int()
		if schema != 1 || manifestString(donor, "kind") != "retained-classic" ||
			manifestString(donor, "installed_manifest_sha256") != currentManifestSHA {
			return nil, packageError("经典引擎保留记录不受支持")
		}
		for path := range old {
			if !retainedClassicAllowed[strings.ToLower(path)] {
				return nil, packageError("经典引擎保留记录含非经典路径")
			}
		}
	}
	from, valid := ParseVersion(manifestString(donor, "version"))
	wantBuild := manifestBuild(donor, from)
	if !valid || wantBuild.IsZero() || !wantBuild.AtLeast(root.MinEmulatorBuild) {
		return nil, errs.New(errs.NotReady, "已安装经典引擎没有可核验的构建版本")
	}
	incomingPaths := map[string]bool{}
	for rel := range incoming {
		incomingPaths[strings.ToLower(rel)] = true
	}
	owned := map[string]fileSpec{}
	for rel, spec := range old {
		key := strings.ToLower(rel)
		if !retainedClassicAllowed[key] {
			continue
		}
		if incomingPaths[key] && classicShared[strings.TrimPrefix(key, emulatorPrefix)] {
			continue
		}
		if _, dup := owned[key]; dup || incomingPaths[key] {
			return nil, packageError("经典引擎文件与清单中其他条目冲突：%s", rel)
		}
		owned[key] = spec
	}
	for _, rel := range []string{"emulator.exe", "source.properties", "qemu/windows-x86_64/qemu-system-x86_64.exe", "qemu/windows-x86_64/qemu-system-x86_64-headless.exe"} {
		if spec, ok := owned[emulatorPrefix+rel]; !ok || spec.size <= 0 {
			return nil, errs.New(errs.NotReady, "已安装经典引擎的原始清单不完整；未更改原安装")
		}
	}
	keys := make([]string, 0, len(owned))
	for rel := range owned {
		keys = append(keys, rel)
	}
	sort.Strings(keys)
	receiptFiles := jsonord.NewObject()
	copied := make([]string, 0, len(keys))
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return nil, errs.Wrap(errs.Canceled, err, "已取消")
		}
		rel := strings.TrimPrefix(key, emulatorPrefix)
		src, err := retainedPath(l.emulator(), rel, false)
		if err != nil {
			return nil, fmt.Errorf("经典引擎文件无法读取：%s: %w", rel, err)
		}
		spec := owned[key]
		// Check original bytes against the original manifest, then recheck the
		// copied bytes; the destination may never replace a staged file.
		if err := verifyRetainedFile(src, spec); err != nil {
			return nil, err
		}
		dst, err := retainedPath(l.stageEmulator(), rel, true)
		if err != nil {
			return nil, err
		}
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			return nil, packageError("暂存区已包含经典引擎文件：%s", rel)
		}
		if err := copyRetainedExclusive(src, dst); err != nil {
			return nil, err
		}
		if err := verifyRetainedFile(dst, spec); err != nil {
			return nil, err
		}
		copied = append(copied, dst)
		obj := jsonord.NewObject()
		obj.Obj().Set("size", jsonord.NewInt(spec.size))
		obj.Obj().Set("sha256", jsonord.NewString(spec.sha256))
		receiptFiles.Obj().Set(key, obj)
	}
	if err := checkEmulator(l.stageEmulator(), wantBuild, from); err != nil {
		return nil, err
	}
	receipt := jsonord.NewObject()
	receipt.Obj().Set("schema", jsonord.NewInt(1))
	receipt.Obj().Set("kind", jsonord.NewString("retained-classic"))
	receipt.Obj().Set("version", jsonord.NewString(from.String()))
	if original := donor.Get("build"); original.Kind() != jsonord.Null {
		receipt.Obj().Set("build", original.Clone())
	}
	receipt.Obj().Set("files", receiptFiles)
	installedManifestSHA, err := hashFile(l.pkgAt(manifestName))
	if err != nil {
		return nil, err
	}
	receipt.Obj().Set("installed_manifest_sha256", jsonord.NewString(installedManifestSHA))
	if err := writeRetainedExclusive(filepath.Join(l.stageEmulator(), retainedClassicFile), 0600, func(out *os.File) error {
		_, err := out.Write(receipt.MarshalPython())
		return err
	}); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, errs.Wrap(errs.Canceled, err, "已取消")
	}
	return lockRetainedImages(copied)
}

func verifyRetainedFile(path string, spec fileSpec) error {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || isReparsePoint(st) || st.Size() != spec.size {
		return packageError("经典引擎文件大小或类型不符：%s", filepath.Base(path))
	}
	sum, err := hashFile(path)
	if err != nil || sum != spec.sha256 {
		return packageError("经典引擎文件校验失败：%s", filepath.Base(path))
	}
	return nil
}

func copyRetainedExclusive(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := root.OpenShared(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeRetainedExclusive(dst, 0644, func(out *os.File) error {
		_, err := io.Copy(out, in)
		return err
	})
}
func writeRetainedExclusive(dst string, mode os.FileMode, write func(*os.File) error) error {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if err = write(out); err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
