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
	"modavd/internal/emu/sharedisk"
	"modavd/internal/errs"
	"modavd/internal/keymap"
)

// Headroom must remain free both in the initial estimate and when a sparse
// copy has to write the entire file.
const Headroom = 2 << 30

type copyBudget struct {
	remaining int64 // planned allocations after the current file
	total     int64 // progress target, including any full-file fallbacks
}

// CopyBase preserves sparse ranges when sealing an instance's local seed.
func (m Copier) CopyBase(ctx context.Context, from, to string) error {
	info, err := os.Stat(from)
	if err != nil {
		return err
	}
	f := File{rel: filepath.Base(from), reflink: true, size: info.Size(), alloc: Occupied(from, info.Size())}
	return m.copyCloneFile(ctx, 0, f, from, to, &copyBudget{}, make([]byte, 4<<20), func(int64) {})
}

// Amount keeps small per-instance changes visible in shared clone progress.
func (m Copier) Amount(n, total int64) string {
	if m.SharedImage != "" && total < 1<<30 {
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return disk.GiB(n)
}

// Copy copies files from srcDir to dstDir (which exists), reporting progress by bytes.
func (m Copier) Copy(ctx context.Context, src int, srcDir, dstDir string, files []File, need int64,
	progress func(contract.Progress)) (int64, error) {
	var done int64
	budget := copyBudget{remaining: need, total: need}
	last := time.Time{}
	report := func(force bool) {
		if progress == nil || (!force && time.Since(last) < 500*time.Millisecond) {
			return
		}
		last = time.Now()
		permille := 1000
		if budget.total > 0 {
			permille = int(done * 1000 / budget.total)
		}
		progress(contract.Progress{Step: "copy", Message: fmt.Sprintf("正在复制实例 %d（%s / %s）", src, m.Amount(done, budget.total), m.Amount(budget.total, budget.total)),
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
		// Subtract planned allocations, not progress. A previous fallback
		// may already have written more than its original estimate.
		if m.KeepsHoles {
			budget.remaining -= f.alloc
		}
		if f.alternate != "" {
			from = f.alternate
		}
		if f.privateBase != "" {
			v := sharedisk.Volume{Overlay: from, Local: filepath.Join(srcDir, f.privateBase), Run: m.RunImage, Free: m.DiskFree, CopyBase: m.CopyBase}
			if err := v.PrivateCopy(ctx, to); err != nil {
				return done, err
			}
			done += f.alloc
			report(false)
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
		if err := m.copyCloneFile(ctx, src, f, from, to, &budget, buf, func(n int64) { done += n; report(false) }); err != nil {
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
	// Skipped directories and missing files must not leave a registered
	// copy with a broken local chain. Some backings sort after the layer.
	for _, f := range files {
		if f.localBase != "" {
			if err := checkBacking(filepath.Join(dstDir, filepath.Dir(f.rel), f.localBase)); err != nil {
				return done, err
			}
		}
	}
	// Allocated zero pages may have been omitted and the last page may
	// be partial. Finish against the bytes copied, not the space estimate.
	budget.total = done
	report(true)
	return done, nil
}

func (m Copier) copyCloneFile(ctx context.Context, index int, f File, from, to string, budget *copyBudget, buf []byte, added func(int64)) error {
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
	if f.reflink {
		if err := ctx.Err(); err != nil {
			return err
		}
		if handled, err := cloneExtents(from, to, f.size); handled || err != nil {
			if err == nil {
				added(f.alloc)
				err = ctx.Err()
			}
			return err
		}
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
		if want := uint64(f.size) + uint64(budget.remaining) + Headroom; want > free {
			shortMiB := (want - free + (1 << 20) - 1) >> 20
			return errs.WithDetail(errs.Newf(errs.PrecheckFailed, "复制剩余文件并预留 2 GiB 空间还差 %d MiB", shortMiB).
				WithOutput(f.rel).WithAdvice("先腾出空间再复制"), errs.Reason, "disk_space")
		}
		budget.total += f.size - f.alloc
	}
	return disk.CopyFileSync(ctx, from, to, buf, added)
}
