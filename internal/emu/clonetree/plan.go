package clonetree

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"modavd/internal/emu/disk"
	"modavd/internal/emu/sharedisk"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/root"
)

// Copier plans and copies instance files. Index allocation, metadata publication
// and rollback of a partially created instance belong to the caller.
type Copier struct {
	BeforeFirstBoot bool
	RequireKeyDisk  bool
	// SharedImage is an already validated overlay for sibling copies.
	SharedImage string
	RunImage    func(context.Context, time.Duration, ...string) ([]byte, []byte, int, error)
	DiskFree    func(string) (uint64, error)
	SparseCopy  func(context.Context, string, string, int64, []byte, func(int64)) (bool, error)
	KeepsHoles  bool
	LockConfig  func(int) (*root.InstanceLock, error)
	BackupDirs  []string
}

// cloneQemuImgTimeout bounds one qemu-img info / rebase; a convert (flattening) gets cloneConvertTimeout.
const (
	cloneQemuImgTimeout = 2 * time.Minute
	cloneConvertTimeout = 3 * time.Hour
)

// cloneSkipDirs and cloneSkipFiles are left out of the copy (names inside the instance directory, any case).
var (
	cloneSkipDirs  = []string{"snapshots", "tmpAdbCmds"}
	cloneSkipFiles = []string{root.StorageOwner, "hardware-qemu.ini", "emu-launch-params.txt", disk.UserdataCompactTmp, "userdata.cmp"}
)

// File is one file of the copy: rel inside the instance directory, size in bytes (the logical length), alloc
// (what it really occupies on the host: a sparse disk counts only its allocated ranges), and how a qcow2 disk is
// carried over.
type File struct {
	reflink     bool // optional private extent copy for shared clones only
	alternate   string
	privateBase string
	rel         string
	size        int64
	alloc       int64
	// rebase: replace an absolute or source-dependent reference in the copy
	// (qemu-img rebase -u). flatten: make a standalone copy of this image.
	rebase     string
	rebaseFmt  string
	sharedBase string // verified raw backing of a relative shared overlay
	localBase  string // file inside the tree required by this layer after copying
	flatten    bool
	isDir      bool // a directory (created, not copied)
}

// Occupied is what path really occupies on the host (sparse holes excluded), size when the platform cannot say
// or when it occupies the whole length anyway (a plain file's cluster rounding must not count as more).
func Occupied(path string, size int64) int64 {
	if n, err := occupied(path); err == nil && n < uint64(size) {
		return int64(n)
	}
	return size
}

func (m Copier) Skips(rel string, dir bool) bool {
	base := filepath.Base(rel)
	if dir {
		if slices.ContainsFunc(m.BackupDirs, func(d string) bool { return strings.EqualFold(rel, d) }) {
			return true
		}
		for _, d := range cloneSkipDirs {
			if strings.EqualFold(rel, d) {
				return true
			}
		}
		return false
	}
	if strings.EqualFold(rel, sharedisk.Marker) || strings.EqualFold(filepath.Ext(base), ".lock") {
		return true
	}
	if strings.HasPrefix(strings.ToLower(base), disk.KeyBackupPrefix) && strings.EqualFold(filepath.Ext(base), ".bak") {
		return true
	}
	if strings.Contains(strings.ToLower(base), ".modavd-") && strings.EqualFold(filepath.Ext(base), ".tmp") {
		return true // a WriteIni temp of a writer that died
	}
	for _, f := range cloneSkipFiles {
		if strings.EqualFold(rel, f) {
			return true
		}
	}
	return false
}

// insideDir: path is dir or below it (both cleaned, any case on Windows).
func insideDir(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// Plan lists what to copy from src and how; need is the bytes the copy writes. spec is the source instance's
// engine and imageDir the directory of the root's read-only system images (config.ini's image.sysdir.1).
func (m Copier) Plan(ctx context.Context, src string, spec engine.Spec, imageDir string) (files []File, need int64, err error) {
	// A full clone drops the marker. Check it before walking the tree, even
	// if the layer is missing or now names a local backing. A shared clone
	// already validated its source and may be staging a different layer.
	overlay := spec.DataDiskOverlay()
	var sawLayer, sawBase, sawKey bool
	var needPrivateCopy bool
	var private File
	if m.SharedImage == "" && overlay != "" {
		id, err := sharedisk.Current(filepath.Join(src, overlay))
		if err != nil {
			return nil, 0, err
		}
		needPrivateCopy = id != ""
	}
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return errs.Wrap(errs.Internal, werr, "无法读取原实例的文件夹").WithOutput(werr.Error())
		}
		if path == src {
			return nil
		}
		rel, _ := filepath.Rel(src, path)
		if m.Skips(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			files = append(files, File{rel: rel, isDir: true})
			return nil
		}
		sawLayer = sawLayer || rel == overlay
		sawBase = sawBase || rel == spec.DataDiskBacking()
		if m.SharedImage != "" && rel == overlay {
			fi, err := os.Stat(m.SharedImage)
			if err != nil {
				return err
			}
			charge := fi.Size()
			if m.KeepsHoles {
				charge = Occupied(m.SharedImage, charge)
			}
			files = append(files, File{rel: rel, size: fi.Size(), alloc: charge, alternate: m.SharedImage, reflink: true})
			return nil
		}
		// a link to a file is copied as the file it points to (a standalone copy); anything else that is not a plain
		// file (a link to a directory, a device) is not something an instance has
		fi, err := os.Stat(path)
		if err != nil {
			return errs.Wrap(errs.Internal, err, "无法读取原实例文件").WithOutput(path + ": " + err.Error())
		}
		if !fi.Mode().IsRegular() {
			return errs.New(errs.Unsupported, "实例文件夹里有不支持复制的文件").WithOutput(path)
		}
		f := File{rel: rel, size: fi.Size()}
		ext := strings.ToLower(filepath.Ext(rel))
		f.reflink = m.SharedImage != "" && (ext == ".img" || ext == ".qcow2" || rel == "initrd")
		f.alloc = Occupied(path, f.size)
		if strings.EqualFold(filepath.Ext(rel), ".qcow2") {
			if shared, ok := spec.Shared(rel); ok {
				if shared.CheckBacking {
					sawKey = true
					if err := m.cloneSharedBacking(ctx, src, &f, imageDir); err != nil {
						return err
					}
				}
			} else {
				if err := m.cloneBacking(ctx, src, &f); err != nil {
					return err
				}
				if needPrivateCopy && rel == overlay {
					f.privateBase = spec.DataDiskBacking()
					needPrivateCopy = false
				}
			}
		}
		if f.privateBase != "" {
			private = f
		} else {
			files = append(files, f)
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	if needPrivateCopy {
		return nil, 0, errs.New(errs.PrecheckFailed, "实例配置已变更，请重新复制")
	}
	if overlay != "" && !sawLayer && (sawBase || sawKey || !m.BeforeFirstBoot || m.SharedImage != "") {
		return nil, 0, missingDisk(filepath.Join(src, overlay))
	}
	if sawLayer {
		// An initialized Play instance requires a key. Older images can
		// have no key disk at all. A missing private layer on a system
		// which provides a key disk would prevent the copy from booting.
		for _, layer := range spec.SharedOverlays {
			if !layer.CheckBacking {
				continue
			}
			base := filepath.Join(imageDir, strings.TrimSuffix(layer.Name, ".qcow2"))
			if _, err := os.Lstat(base); !m.RequireKeyDisk && os.IsNotExist(err) {
				continue
			}
			if err := checkBacking(filepath.Join(src, layer.Name)); err != nil {
				return nil, 0, err
			}
		}
	}
	if err := m.planLocalBases(ctx, src, files); err != nil {
		return nil, 0, err
	}
	// Rebuild against the local seed last. The space check then sees
	// what all other files actually used, including any dense fallbacks.
	if private.privateBase != "" {
		files = append(files, private)
	}
	for _, f := range files {
		if f.flatten || m.KeepsHoles {
			need += f.alloc
		} else {
			need += f.size
		}
	}
	return files, need, nil
}

func missingDisk(path string) error {
	return errs.New(errs.PrecheckFailed, "原实例缺少磁盘文件，无法完整复制").WithOutput(path)
}

func checkBacking(path string) error {
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return missingDisk(path)
	}
	return nil
}

// A local .img may itself be a qcow2 layer. Copying its bytes could leave
// the destination tied to a third file, even to a later occupant of src.
// Flatten such a seed, preserving the overlay and its local reference.
func (m Copier) planLocalBases(ctx context.Context, src string, files []File) error {
	for _, f := range files {
		if f.localBase == "" {
			continue
		}
		rel := filepath.Join(filepath.Dir(f.rel), f.localBase)
		idx := slices.IndexFunc(files, func(g File) bool {
			p, err := filepath.Rel(g.rel, rel)
			return err == nil && p == "."
		})
		if idx < 0 || files[idx].isDir {
			return missingDisk(filepath.Join(src, rel))
		}
		if f.rebaseFmt == "raw" {
			continue
		}
		path := filepath.Join(src, rel)
		base, err := m.cloneQemuImgInfo(ctx, path)
		if err != nil {
			return err
		}
		if (f.rebaseFmt != "" && base.Format != f.rebaseFmt) || (base.Format != "raw" && base.Format != "qcow2") || base.VirtualSize <= 0 {
			return errs.New(errs.PrecheckFailed, "数据盘文件不是支持的格式").WithOutput(path)
		}
		if len(base.Snapshots) != 0 {
			return errs.Newf(errs.Unsupported, "实例磁盘内有 %d 个快照，不能复制", len(base.Snapshots)).WithOutput(path).
				WithAdvice("先删掉快照再复制")
		}
		if base.BackingFilename != "" {
			seed := &files[idx]
			seed.flatten = true
			seed.localBase = ""
			seed.alloc = max(seed.alloc, base.VirtualSize+base.VirtualSize/100+1<<20)
		}
	}
	return nil
}

// cloneBacking decides how the disk f (rel set) is carried over, from its backing file name.
func (m Copier) cloneBacking(ctx context.Context, src string, f *File) error {
	path := filepath.Join(src, f.rel)
	info, err := m.overlayInfo(ctx, path)
	if err != nil {
		return err
	}
	if len(info.Snapshots) > 0 {
		return errs.Newf(errs.Unsupported, "实例磁盘内有 %d 个快照，不能复制", len(info.Snapshots)).WithOutput(path).
			WithAdvice("先删掉快照再复制")
	}
	b := info.BackingFilename
	if b == "" {
		return nil
	}
	resolved := filepath.Clean(b)
	if !filepath.IsAbs(b) {
		resolved = filepath.Join(filepath.Dir(path), b)
	}
	if insideDir(src, resolved) {
		// qemu-img info can succeed even if the named backing is gone.
		if err := checkBacking(resolved); err != nil {
			return err
		}
		rel, err := filepath.Rel(filepath.Dir(path), resolved)
		if err != nil {
			return errs.Wrap(errs.Internal, err, "无法确定副本所需的磁盘文件位置").WithOutput(b + ": " + err.Error())
		}
		f.localBase, f.rebaseFmt = rel, info.BackingFilenameFmt
		if filepath.FromSlash(b) != rel {
			f.rebase = rel
		}
		return nil
	}
	// outside the instance: the copy is flattened, which may need up to the backing's size more
	f.flatten = true
	addBacking := func(p string) {
		if fi, err := os.Stat(p); err == nil {
			f.size += fi.Size()
			f.alloc += Occupied(p, fi.Size())
		}
	}
	if filepath.IsAbs(b) {
		addBacking(b)
	} else {
		addBacking(filepath.Join(filepath.Dir(path), b))
	}
	return nil
}

// cloneSharedBacking checks a shared overlay before the copy keeps it whole: its backing must be the root's read-only
// image at imageDir\<image>, and that image must exist. A flattened key disk does not boot, so anything else refuses
// the copy instead of falling back to convert.
func (m Copier) cloneSharedBacking(ctx context.Context, src string, f *File, imageDir string) error {
	path := filepath.Join(src, f.rel)
	info, err := m.overlayInfo(ctx, path)
	if err != nil {
		return err
	}
	want := filepath.Join(imageDir, strings.TrimSuffix(filepath.Base(f.rel), filepath.Ext(f.rel)))
	b := info.BackingFilename
	if b == "" {
		return errs.New(errs.PrecheckFailed, "原实例的磁盘没有引用基础镜像，副本无法开机").WithOutput(path).
			WithAdvice("请先补全系统镜像组件，再启动原实例一次")
	}
	if !filepath.IsAbs(b) {
		b = filepath.Join(filepath.Dir(path), b)
	}
	b = filepath.Clean(b)
	same := b == want
	if !same {
		// The root may be reached through a junction or another spelling: the
		// same file by identity is still the standard image.
		if sb, errB := os.Stat(b); errB == nil {
			if sw, errW := os.Stat(want); errW == nil {
				same = os.SameFile(sb, sw)
			}
		}
	}
	if !same {
		return errs.New(errs.PrecheckFailed, "原实例磁盘引用的系统镜像与这台实例不符，不能复制").WithOutput(fmt.Sprintf("%s: %s; expected %s", path, b, want)).
			WithAdvice("请恢复原实例配套的系统镜像再复制")
	}
	// A spelling that traverses the source directory may stop resolving
	// after deletion. Only preserve the direct route to the SDK.
	name := filepath.FromSlash(info.BackingFilename)
	if !filepath.IsAbs(name) {
		rel, err := filepath.Rel(filepath.Dir(path), want)
		if err == nil && name == rel {
			f.sharedBase = want
		} else {
			f.rebase, f.rebaseFmt = want, "raw"
		}
	} else if name != want {
		f.rebase, f.rebaseFmt = want, "raw"
	}
	if fi, err := os.Stat(want); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return errs.New(errs.PrecheckFailed, "缺少原实例磁盘依赖的系统镜像，不能复制").WithOutput(path + ": " + want).
			WithAdvice("先补全系统镜像组件")
	}
	return nil
}

func (m Copier) overlayInfo(ctx context.Context, path string) (*disk.QemuImgInfoResult, error) {
	info, err := m.cloneQemuImgInfo(ctx, path)
	if err == nil && (info.Format != "qcow2" || info.VirtualSize <= 0) {
		return nil, errs.New(errs.PrecheckFailed, "数据盘文件不是支持的格式").WithOutput(path)
	}
	return info, err
}

func (m Copier) cloneQemuImgInfo(ctx context.Context, image string) (*disk.QemuImgInfoResult, error) {
	so, se, code, err := m.RunImage(ctx, cloneQemuImgTimeout, "info", "--output=json", image)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, errs.New(errs.Internal, "无法复制实例，读取原实例的磁盘信息时出错，没能识别原因").WithOutput(fmt.Sprintf("qemu-img info (exit %d): %s", code, disk.QemuImgFail(so, se)))
	}
	return disk.DecodeQemuImgInfo(so)
}

// RelativePath identifies a planned source entry relative to the instance directory.
func (f File) RelativePath() string { return f.rel }
