package clonetree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/emu/disk"
	"modavd/internal/errs"
	"modavd/internal/keymap"
)

// Copy copies files from srcDir to dstDir (which exists), reporting progress by bytes.
func (m Copier) Copy(ctx context.Context, src int, srcDir, dstDir string, files []File, need int64,
	progress func(contract.Progress)) (int64, error) {
	var done int64
	last := time.Time{}
	report := func(force bool) {
		if progress == nil || (!force && time.Since(last) < 500*time.Millisecond) {
			return
		}
		last = time.Now()
		permille := 1000
		if need > 0 {
			permille = int(done * 1000 / need)
		}
		progress(contract.Progress{Step: "copy", Message: fmt.Sprintf("正在复制实例 %d（%s / %s）", src, disk.GiB(done), disk.GiB(need)),
			Done: min(permille, 1000), Total: 1000})
	}
	report(true)
	buf := make([]byte, 4<<20)
	for _, f := range files {
		if err := contract.CtxErr(ctx); err != nil {
			return done, err
		}
		from, to := filepath.Join(srcDir, f.rel), filepath.Join(dstDir, f.rel)
		if f.isDir {
			if err := os.Mkdir(to, 0o755); err != nil {
				return done, errs.Wrap(errs.Internal, err, fmt.Sprintf("实例 %d 复制失败，无法创建副本文件夹", src)).WithOutput(fmt.Sprintf("%s: %v", to, err)).WithAdvice("请确认可以在实例所在的文件夹中新建文件夹")
			}
			continue
		}
		if f.flatten {
			so, se, code, err := m.RunImage(ctx, cloneConvertTimeout, "convert", "-O", "qcow2", from, to)
			if err != nil {
				return done, err
			}
			if code != 0 {
				return done, errs.Newf(errs.Internal, "实例 %d 复制失败，磁盘没有复制完整，没能识别原因", src).WithOutput(fmt.Sprintf("qemu-img convert (exit %d): %s", code, disk.QemuImgFail(so, se)))
			}
			if err := disk.SyncFile(to); err != nil {
				return done, errs.Wrap(errs.Internal, err, fmt.Sprintf("实例 %d 复制失败，无法保存磁盘副本", src)).WithOutput(fmt.Sprintf("%s: %v", to, err))
			}
			done += f.alloc
			report(false)
			continue
		}
		if err := m.copyCloneFile(ctx, src, f, from, to, buf, func(n int64) { done += n; report(false) }); err != nil {
			return done, err
		}
		// Sibling copies keep their relative reference. Another storage
		// parent can be on a different volume from the shared SDK image.
		if f.sharedBase != "" && filepath.Dir(srcDir) != filepath.Dir(dstDir) {
			f.rebase, f.rebaseFmt = f.sharedBase, "raw"
		}
		if f.rebase != "" {
			args := []string{"rebase", "-u", "-b", f.rebase}
			if f.rebaseFmt != "" {
				args = append(args, "-F", f.rebaseFmt)
			}
			so, se, code, err := m.RunImage(ctx, cloneQemuImgTimeout, append(args, to)...)
			if err != nil {
				return done, err
			}
			if code != 0 {
				return done, errs.Newf(errs.Internal, "实例 %d 复制失败，无法更新副本引用的磁盘位置，没能识别原因", src).WithOutput(fmt.Sprintf("qemu-img rebase (exit %d): %s", code, disk.QemuImgFail(so, se)))
			}
		}
	}
	report(true)
	return done, nil
}

func (m Copier) copyCloneFile(ctx context.Context, index int, f File, from, to string, buf []byte, added func(int64)) error {
	if strings.EqualFold(f.rel, keymap.FileName) {
		// Match Delete's lock order. Keep the source stable only while this
		// small file is copied, so a disk copy need not block keymap editing.
		lock, err := m.LockConfig(index)
		if err != nil {
			return err
		}
		var copied int64
		err = disk.CopyFileSync(ctx, from, to, buf, func(n int64) { copied += n })
		lock.Unlock()
		added(copied)
		return err
	}
	// A sparse disk (the new engine's raw data disk) keeps its holes: only the allocated ranges are written, into a
	// target marked sparse. Non-sparse files, and platforms without the support, go through the ordinary copy.
	if handled, err := m.SparseCopy(ctx, from, to, f.size, buf, added); handled || err != nil {
		return err
	}
	if m.KeepsHoles && f.alloc < f.size {
		// The plan counted what the source occupies, but this volume cannot keep the holes: the ordinary copy
		// writes the whole length. Check the room again before writing it, instead of filling the disk.
		free, err := m.DiskFree(filepath.Dir(to))
		if err != nil {
			return errs.Wrap(errs.Internal, err, "无法读取目标磁盘的剩余空间").WithOutput(err.Error())
		}
		if uint64(f.size) > free {
			return errs.Newf(errs.PrecheckFailed, "复制这个文件需要 %s 空间，但目标磁盘只剩 %s", disk.GiB(f.size), disk.GiB(int64(free))).WithOutput(f.rel).
				WithAdvice("先腾出空间再复制")
		}
	}
	return disk.CopyFileSync(ctx, from, to, buf, added)
}
