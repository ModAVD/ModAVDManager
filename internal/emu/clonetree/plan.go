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
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// Copier plans and copies instance files. Index allocation, metadata publication
// and rollback of a partially created instance belong to the caller.
type Copier struct {
	RunImage   func(context.Context, time.Duration, ...string) ([]byte, []byte, int, error)
	DiskFree   func(string) (uint64, error)
	SparseCopy func(context.Context, string, string, int64, []byte, func(int64)) (bool, error)
	KeepsHoles bool
	LockConfig func(int) (*root.InstanceLock, error)
	BackupDirs []string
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
	rel   string
	size  int64
	alloc int64
	// rebase: the backing is the absolute path of a file inside the source directory; the copy gets this relative
	// name instead (qemu-img rebase -u). flatten: the backing is outside; the copy is a standalone image.
	rebase     string
	rebaseFmt  string
	sharedBase string // verified raw backing of a relative shared overlay
	flatten    bool
	isDir      bool // a directory (created, not copied)
}

// Occupied is what path really occupies on the host (sparse holes excluded), size when the platform cannot say
// or when it occupies the whole length anyway (a plain file's cluster rounding must not count as more).
func Occupied(path string, size int64) int64 {
	if n, err := host.AllocatedFileBytes(path); err == nil && n < uint64(size) {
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
	if strings.EqualFold(filepath.Ext(base), ".lock") {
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
		f.alloc = Occupied(path, f.size)
		if strings.EqualFold(filepath.Ext(rel), ".qcow2") {
			if shared, ok := spec.Shared(rel); ok {
				if shared.CheckBacking {
					if err := m.cloneSharedBacking(ctx, src, &f, imageDir); err != nil {
						return err
					}
				}
			} else if err := m.cloneBacking(ctx, src, &f); err != nil {
				return err
			}
		}
		files = append(files, f)
		// What the copy will write: flattening always makes a fresh qcow2 (sized like the data), otherwise what
		// the platform's copy writes: the allocated ranges where holes are kept, the whole length where not.
		if f.flatten || m.KeepsHoles {
			need += f.alloc
		} else {
			need += f.size
		}
		return nil
	})
	return files, need, err
}

// cloneBacking decides how the disk f (rel set) is carried over, from its backing file name.
func (m Copier) cloneBacking(ctx context.Context, src string, f *File) error {
	path := filepath.Join(src, f.rel)
	info, err := m.cloneQemuImgInfo(ctx, path)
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
	if !filepath.IsAbs(b) {
		if insideDir(src, filepath.Join(filepath.Dir(path), b)) {
			return nil // relative inside: the copy keeps the chain
		}
	} else if insideDir(src, filepath.Clean(b)) {
		rel, err := filepath.Rel(filepath.Dir(path), filepath.Clean(b))
		if err != nil {
			return errs.Wrap(errs.Internal, err, "无法确定副本所需的磁盘文件位置").WithOutput(b + ": " + err.Error())
		}
		f.rebase, f.rebaseFmt = rel, info.BackingFilenameFmt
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
	info, err := m.cloneQemuImgInfo(ctx, path)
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
	same := strings.EqualFold(b, filepath.Clean(want))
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
	if !filepath.IsAbs(info.BackingFilename) {
		f.sharedBase = want
	}
	if fi, err := os.Stat(want); err != nil || !fi.Mode().IsRegular() {
		return errs.New(errs.PrecheckFailed, "缺少原实例磁盘依赖的系统镜像，不能复制").WithOutput(path + ": " + want).
			WithAdvice("先补全系统镜像组件")
	}
	return nil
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
