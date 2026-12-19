package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

const retainedClassicFile = root.RetainedClassicFile

const updateFileSystemAdvice = "FAT/exFAT 等文件系统不能按文件身份安全锁定程序。请将整个根目录复制到支持的 NTFS 卷，再使用管理器内更新。"

var classicShared = map[string]bool{
	"libglib2_windows_msvc-x86_64.dll": true, "concrt140.dll": true,
	"msvcp140.dll": true, "msvcp140_1.dll": true, "msvcp140_2.dll": true,
	"msvcp140_atomic_wait.dll": true, "msvcp140_codecvt_ids.dll": true,
	"vccorlib140.dll": true, "vcruntime140.dll": true, "vcruntime140_1.dll": true,
	"vcruntime140_threads.dll": true,
}

// needsRetainedClassic is a read-only snapshot used by update advice without
// start/create locks. Retention during the transaction is rechecked while
// holding those locks. An unreadable or ambiguous registration/config still
// requires Classic.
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
			(absolutePath != "" && !strings.EqualFold(filepath.Clean(filepath.FromSlash(absolutePath)), in.Dir) && !avd.RegistrationMoved(u.Root, in.Index, reg)) {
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

type retainedDonor struct {
	files           map[string]fileSpec
	from            Version
	build           root.EmuBuild
	previousReceipt bool
}

type retainedSourceCheck uint8

const (
	retainedMetadata retainedSourceCheck = iota
	retainedCore
	retainedFull
)

func (u *Updater) classicDonor(ctx context.Context, check retainedSourceCheck) (retainedDonor, error) {
	l := u.l
	// No source engine to preserve in an already valid Next-only root. The
	// missing-ledger case is allowed only if no Classic sentinels are present.
	fi, statErr := os.Lstat(l.at(manifestName))
	if statErr != nil || !fi.Mode().IsRegular() || isReparsePoint(fi) {
		return retainedDonor{}, errs.New(errs.NotReady, "无法确认已安装经典引擎的原始清单；未更改原安装")
	}
	donor, ok, err := loadManifest(l.at(manifestName))
	if err != nil || !ok {
		return retainedDonor{}, errs.New(errs.NotReady, "无法确认已安装经典引擎的原始清单；未更改原安装")
	}
	old, err := manifestFiles(donor)
	if err != nil {
		return retainedDonor{}, err
	}
	repeat := packageNextOnly(donor, old)
	if repeat {
		currentManifestSHA, err := hashFile(l.at(manifestName))
		if err != nil {
			return retainedDonor{}, err
		}
		ledger := filepath.Join(l.emulator(), retainedClassicFile)
		fi, err := os.Lstat(ledger)
		if errors.Is(err, os.ErrNotExist) {
			for _, rel := range []string{"emulator.exe", "source.properties", "qemu"} {
				if _, e := os.Lstat(filepath.Join(l.emulator(), rel)); !errors.Is(e, os.ErrNotExist) {
					return retainedDonor{}, classicOverlayError(errs.New(errs.NotReady, "经典引擎没有可核验的保留记录；未更改原安装"))
				}
			}
			return retainedDonor{}, nil
		}
		if err != nil || !fi.Mode().IsRegular() || isReparsePoint(fi) || fi.Size() > 256<<10 {
			return retainedDonor{}, errs.New(errs.NotReady, "经典引擎保留记录无法安全读取")
		}
		donor, ok, err = loadManifest(ledger)
		if err != nil || !ok {
			return retainedDonor{}, errs.New(errs.NotReady, "经典引擎保留记录不可读")
		}
		old, err = manifestFiles(donor)
		if err != nil {
			return retainedDonor{}, err
		}
		schema, _ := donor.Get("schema").Int()
		if schema != 1 || manifestString(donor, "kind") != "retained-classic" {
			return retainedDonor{}, packageError("经典引擎保留记录不受支持")
		}
		if manifestString(donor, "installed_manifest_sha256") != currentManifestSHA {
			return retainedDonor{}, classicOverlayError(packageError("经典引擎保留记录与当前整包清单不符"))
		}
		for path := range old {
			if !root.RetainableClassicPath(path) {
				return retainedDonor{}, packageError("经典引擎保留记录含非经典路径")
			}
		}
	}
	from, valid := ParseVersion(manifestString(donor, "version"))
	wantBuild := manifestBuild(donor, from)
	if !valid || wantBuild.IsZero() || !wantBuild.AtLeast(root.MinEmulatorBuild) {
		return retainedDonor{}, errs.New(errs.NotReady, "已安装经典引擎没有可核验的构建版本")
	}
	if repeat {
		build, ok := u.Root.EmulatorBuild()
		core := 0
		for rel, spec := range old {
			if root.ClassicRetentionCore(rel) {
				core++
			}
			if check == retainedFull {
				path, err := retainedPath(l.emulator(), rel[len(emulatorPrefix):], false)
				if err != nil {
					return retainedDonor{}, fmt.Errorf("经典引擎文件无法读取：%s: %w", rel, err)
				}
				if err := verifyRetainedFileContext(ctx, path, spec); err != nil {
					return retainedDonor{}, err
				}
			}
		}
		if !ok || build != wantBuild || core != 4 ||
			check == retainedCore && !root.VerifyRetainedClassic(l.emulator(), l.at(manifestName), wantBuild) {
			return retainedDonor{}, packageError("保留的经典引擎与安装清单或核验记录不符")
		}
	}
	return retainedDonor{files: old, from: from, build: wantBuild, previousReceipt: repeat}, nil
}

func classicRetentionBytes(files map[string]fileSpec) (int64, error) {
	var total int64
	for rel, spec := range files {
		if root.RetainableClassicPath(rel) {
			if spec.size > 1<<62-total {
				return 0, packageError("已安装经典引擎的原始清单不完整；未更改原安装")
			}
			total += spec.size
		}
	}
	return total, nil
}

func (u *Updater) checkKnownClassicSource(ctx context.Context, check retainedSourceCheck) (int64, error) {
	// This guard never authorizes a copy. For a first dual-engine update,
	// preflight only checks the known core files and size; non-core corrupt
	// files are detected during installation. A repeated update hashes the
	// entire bound receipt only on actual Prepare, not on Check.
	if !root.CurrentPlatform().Windows() || !u.needsRetainedClassic() {
		return 0, nil
	}
	donor, err := u.classicDonor(ctx, check)
	if err != nil {
		return 0, classicRepairAdvice(err)
	}
	if len(donor.files) > 0 {
		build, ok := u.Root.EmulatorBuild()
		core := 0
		for rel, spec := range donor.files {
			if !root.ClassicRetentionCore(rel) {
				continue
			}
			path, err := retainedPath(u.l.emulator(), rel[len(emulatorPrefix):], false)
			if err != nil {
				return 0, classicRepairAdvice(fmt.Errorf("经典引擎文件无法读取：%s: %w", rel, err))
			}
			fi, err := os.Lstat(path)
			if err != nil || spec.size <= 0 || !fi.Mode().IsRegular() || isReparsePoint(fi) || fi.Size() != spec.size {
				return 0, classicRepairAdvice(packageError("已安装经典引擎的原始清单不完整；未更改原安装"))
			}
			core++
		}
		if !ok || build != donor.build || core != 4 {
			return 0, classicRepairAdvice(packageError("已安装经典引擎的原始清单不完整；未更改原安装"))
		}
	}
	return classicRetentionBytes(donor.files)
}

const classicOverlayAdvice = "若手工覆盖过新版，请备份实例并恢复覆盖前的完整根目录，再使用管理器内更新。不要继续手工覆盖或删除实例。"

func classicOverlayError(err error) error {
	return errs.As(err).WithAdvice(classicOverlayAdvice)
}

func classicRepairAdvice(err error) error {
	e := errs.As(err)
	if e.Advice != "" || e.Code == errs.Canceled {
		return err
	}
	return e.WithAdvice("请先备份实例，使用上一份正式双引擎整包修复经典引擎及其清单，再重新更新。不要手工覆盖新包或删除实例。")
}

var gateCopiedClassic = lockRetainedImages

func (u *Updater) retainClassic(ctx context.Context, incoming map[string]fileSpec, declared bool, fingerprint string) (func(), error) {
	l := u.l
	donor, err := u.classicDonor(ctx, retainedMetadata)
	if err != nil {
		return nil, classicRepairAdvice(err)
	}
	if donor.files == nil {
		return func() {}, nil
	}
	incomingPaths := map[string]bool{}
	for rel := range incoming {
		incomingPaths[strings.ToLower(rel)] = true
	}
	owned := map[string]fileSpec{}
	names := map[string]string{}
	var skipped []string
	var total int64
	for rel, spec := range donor.files {
		key := strings.ToLower(rel)
		if !strings.HasPrefix(key, emulatorPrefix) || strings.HasPrefix(key, emulatorPrefix+"engine-next/") || strings.HasPrefix(key, emulatorPrefix+"window/") {
			continue
		}
		if !root.RetainableClassicPath(key) {
			if !incomingPaths[key] {
				skipped = append(skipped, rel)
			}
			continue
		}
		if incomingPaths[key] && (classicShared[key[len(emulatorPrefix):]] || declared && classicDiskRuntime(key)) {
			// A prior receipt can cover an old shared file that is not copied
			// this time. Still check that source once, without preferring it
			// over the publisher's new shared file.
			if donor.previousReceipt {
				src, err := retainedPath(l.emulator(), rel[len(emulatorPrefix):], false)
				if err != nil {
					return nil, classicRepairAdvice(fmt.Errorf("经典引擎文件无法读取：%s: %w", rel, err))
				}
				if err := verifyRetainedFileContext(ctx, src, spec); err != nil {
					return nil, classicRepairAdvice(err)
				}
			}
			continue
		}
		if _, dup := owned[key]; dup || incomingPaths[key] {
			return nil, packageError("经典引擎文件与清单中其他条目冲突：%s", rel)
		}
		if spec.size > 1<<62-total {
			return nil, packageError("已安装经典引擎的原始清单不完整；未更改原安装")
		}
		total += spec.size
		owned[key], names[key] = spec, rel
	}
	for _, rel := range []string{"emulator.exe", "source.properties", "qemu/windows-x86_64/qemu-system-x86_64.exe", "qemu/windows-x86_64/qemu-system-x86_64-headless.exe"} {
		if spec, ok := owned[emulatorPrefix+rel]; !ok || spec.size <= 0 {
			return nil, classicRepairAdvice(errs.New(errs.NotReady, "已安装经典引擎的原始清单不完整；未更改原安装"))
		}
	}
	if err := u.checkCopyDiskSpace(total); err != nil {
		return nil, err
	}
	if err := os.Mkdir(l.retainedWork(), 0755); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(owned))
	for rel := range owned {
		keys = append(keys, rel)
	}
	sort.Strings(keys)
	sort.Strings(skipped)
	receiptFiles := jsonord.NewObject()
	planned := make(map[string]fileSpec, len(keys)+1)
	var done int64
	u.progress("installing", "正在保留已安装的经典引擎", 0, 0, total)
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return nil, errs.Wrap(errs.Canceled, err, "已取消")
		}
		full := names[key] // case-sensitive SDK installations need the publisher's spelling
		rel := full[len(emulatorPrefix):]
		src, err := retainedPath(l.emulator(), rel, false)
		if err != nil {
			return nil, classicRepairAdvice(fmt.Errorf("经典引擎文件无法读取：%s: %w", rel, err))
		}
		spec := owned[key]
		dst, err := retainedPath(l.retainedWork(), rel, true)
		if err != nil {
			return nil, err
		}
		if err := copyRetainedExclusive(ctx, src, dst, spec); err != nil {
			if errs.CodeOf(err) == errs.UpdateRejected {
				err = classicRepairAdvice(err)
			}
			return nil, err
		}
		if err := verifyRetainedFileContext(ctx, dst, spec); err != nil {
			return nil, err
		}
		obj := jsonord.NewObject()
		obj.Obj().Set("size", jsonord.NewInt(spec.size))
		obj.Obj().Set("sha256", jsonord.NewString(spec.sha256))
		if root.ClassicRetentionCore(full) {
			id := root.RetainedFileIdentity(dst)
			if id == "" {
				return nil, errs.New(errs.NotReady, "无法确认保留的经典引擎文件身份").WithAdvice(updateFileSystemAdvice)
			}
			obj.Obj().Set("identity", jsonord.NewString(id))
		}
		planned[rel] = spec
		receiptFiles.Obj().Set(full, obj)
		done += spec.size
		u.progress("installing", "正在保留已安装的经典引擎", float64(done)*100/float64(total), done, total)
	}
	receipt := jsonord.NewObject()
	receipt.Obj().Set("schema", jsonord.NewInt(1))
	receipt.Obj().Set("kind", jsonord.NewString("retained-classic"))
	receipt.Obj().Set("version", jsonord.NewString(donor.from.String()))
	if n, legacy := donor.build.LegacyNumber(); legacy {
		receipt.Obj().Set("build", jsonord.NewInt(int64(n)))
	} else {
		receipt.Obj().Set("build", jsonord.NewString(donor.build.VersionText()))
	}
	installedManifestSHA, err := hashFile(l.pkgAt(manifestName))
	if err != nil {
		return nil, err
	}
	receipt.Obj().Set("installed_manifest_sha256", jsonord.NewString(installedManifestSHA))
	receipt.Obj().Set("files", receiptFiles)
	data := receipt.MarshalPython()
	h := sha256.Sum256(data)
	planned[retainedClassicFile] = fileSpec{size: int64(len(data)), sha256: hex.EncodeToString(h[:])}
	if err := writeRetainedExclusive(filepath.Join(l.retainedWork(), retainedClassicFile), 0600, func(out *os.File) error { _, err := out.Write(data); return err }); err != nil {
		return nil, err
	}
	copied, err := l.publishRetainedAttempt(ctx, planned, fingerprint)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errs.Wrap(errs.Canceled, err, "已取消")
		}
		return nil, err
	}
	if err := checkEmulator(l.stageEmulator(), donor.build, donor.from); err != nil {
		return nil, err
	}
	if !root.VerifyRetainedClassic(l.stageEmulator(), l.pkgAt(manifestName), donor.build) {

		return nil, errs.New(errs.NotReady, "无法确认保留的经典引擎文件身份")
	}
	if err := ctx.Err(); err != nil {
		return nil, errs.Wrap(errs.Canceled, err, "已取消")
	}
	release, err := gateCopiedClassic(copied)
	if err != nil {
		return nil, err
	}
	if len(skipped) > 0 {
		u.Log.Infof("旧经典引擎中未纳入保留清单的文件不会带入新版：%s", strings.Join(skipped, "、"))
	}
	return release, nil
}

func verifyRetainedFile(path string, spec fileSpec) error {
	return verifyRetainedFileContext(context.Background(), path, spec)
}

func verifyRetainedFileContext(ctx context.Context, path string, spec fileSpec) error {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || isReparsePoint(st) || st.Size() != spec.size {
		return packageError("经典引擎文件大小或类型不符：%s", filepath.Base(path))
	}
	f, err := root.OpenShared(path)
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) || opened.Size() != spec.size {
		return packageError("经典引擎文件大小或类型不符：%s", filepath.Base(path))
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(retainedCopyReader{ctx: ctx, r: f}, spec.size))
	if err != nil {
		return err
	}
	after, err := f.Stat()
	if err != nil || n != spec.size || after.Size() != spec.size || hex.EncodeToString(h.Sum(nil)) != spec.sha256 {
		return packageError("经典引擎文件校验失败：%s", filepath.Base(path))
	}
	return nil
}

func copyRetainedExclusive(ctx context.Context, src, dst string, spec fileSpec) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	st, err := os.Lstat(src)
	if err != nil || !st.Mode().IsRegular() || isReparsePoint(st) || st.Size() != spec.size {
		return packageError("经典引擎文件大小或类型不符：%s", filepath.Base(src))
	}
	in, err := root.OpenShared(src)
	if err != nil {
		return err
	}
	defer in.Close()
	opened, err := in.Stat()
	if err != nil || !os.SameFile(st, opened) || opened.Size() != spec.size {
		return packageError("经典引擎文件大小或类型不符：%s", filepath.Base(src))
	}
	return writeRetainedExclusive(dst, 0644, func(out *os.File) error {
		// Hash the source during its one copy read. The caller separately
		// hashes the flushed staged file before allowing it to be published.
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(retainedCopyReader{ctx: ctx, r: in}, spec.size))
		if err != nil {
			return err
		}
		after, err := in.Stat()
		if err != nil || n != spec.size || after.Size() != spec.size || hex.EncodeToString(h.Sum(nil)) != spec.sha256 {
			return packageError("经典引擎文件校验失败：%s", filepath.Base(src))
		}
		return nil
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

type retainedCopyReader struct {
	ctx context.Context
	r   io.Reader
}

func (r retainedCopyReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, errs.Wrap(errs.Canceled, err, "已取消")
	}
	return r.r.Read(p)
}
