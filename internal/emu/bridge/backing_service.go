package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// BackingService binds bridge backing verification to a Manager's root, log and qemu-img operations.
type BackingService struct {
	Root        *root.Root
	Log         *logx.Logger
	QemuImgInfo func(ctx context.Context, image string) (*emudisk.QemuImgInfoResult, error)
	RunQemuImg  func(ctx context.Context, timeout time.Duration, args ...string) (stdout, stderr []byte, code int, err error)
}

// Prepare runs under the start lock, only for a cold writable boot.
func (s BackingService) Prepare(ctx context.Context, in *avd.Instance) error {
	marker, err := os.Stat(filepath.Join(in.Dir, contract.WritableSystemMarker))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !marker.Mode().IsRegular() {
		return errs.New(errs.PrecheckFailed, "实例的开机记录无效，不能开机").WithOutput(in.Dir)
	}
	if st, err := os.Lstat(in.Dir); err != nil || !st.IsDir() {
		return errs.New(errs.PrecheckFailed, "无法确认实例的系统文件位置，不能开机").WithOutput(in.Dir)
	}
	proofPath := filepath.Join(in.Dir, BackingFile)
	proofs := map[string]Proof{}
	record, err := os.Lstat(proofPath)
	if err == nil {
		if !record.Mode().IsRegular() || record.Size() > 1<<20 {
			return errs.New(errs.PrecheckFailed, "实例的系统文件记录无效，不能开机").WithOutput(proofPath).WithAdvice("请从这台实例自己的备份恢复")
		}
		data, err := os.ReadFile(proofPath)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(data, &proofs); err != nil || proofs == nil {
			return errs.New(errs.PrecheckFailed, "实例的系统文件记录损坏，不能开机").WithOutput(proofPath).WithAdvice("请从这台实例自己的备份恢复")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	sysdir := filepath.Clean(in.Config.Value("image.sysdir.1"))
	standard := strings.EqualFold(sysdir, filepath.Clean(root.SystemImageDir))
	imageDir := filepath.Join(s.Root.RuntimeSDK(), sysdir)
	var repairs []Disk
	changed := false
	for _, name := range []string{"system.img", "vendor.img"} {
		disk, err := s.Inspect(ctx, filepath.Join(in.Dir, name+".qcow2"), filepath.Join(imageDir, name), standard)
		if err != nil {
			return err
		}
		if disk == nil {
			continue
		}
		proof := proofs[name]
		// Enroll the file named in the existing header, even when a still-live
		// shared SDK uses a different spelling or the root has already been copied.
		path := disk.Old
		if disk.Stale {
			path = disk.Target
		}
		base, err := host.OpenStableRead(path)
		if err != nil {
			if disk.VirtualSize == 0 && errors.Is(err, os.ErrNotExist) {
				return errs.New(errs.NotReady, "缺少实例开机所需的原版系统文件").WithOutput(path).WithAdvice("请先补全系统镜像组件")
			}
			return backingError(disk.Overlay, disk.Old, disk.Target, err.Error())
		}
		defer base.Close() // pin both verified files through every replacement
		if disk.Stale && !proof.MatchesSource(disk.Old) {
			return backingError(disk.Overlay, disk.Old, disk.Target, "原路径已失效，无法用该实例保存的 SHA-256 确认原后备镜像")
		}
		next, err := disk.Verify(ctx, base, proof)
		if err != nil {
			return err
		}
		if next != proof {
			proofs[name] = next
			changed = true
		}
		if disk.Stale {
			repairs = append(repairs, *disk)
		}
	}

	// Check both bases before touching either overlay. Persist both allowed paths
	// first: a retry after either atomic replacement can finish the remaining disk.
	if changed {
		data, err := json.MarshalIndent(proofs, "", "  ")
		if err != nil {
			return err
		}
		if err := WriteProofs(proofPath, data); err != nil {
			return fmt.Errorf("保存执行桥后备镜像记录: %w", err)
		}
	}
	for _, disk := range repairs {
		if err := s.Rebase(ctx, disk); err != nil {
			return err
		}
		s.Log.Infof("实例 %d 已核对 SHA-256，%s 的后备镜像从 %s 改为 %s", in.Index, disk.Overlay, disk.Old, disk.Target)
	}
	return nil
}

func (s BackingService) Inspect(ctx context.Context, overlay, target string, standard bool) (*Disk, error) {
	d := &Disk{Overlay: overlay, Old: target, Target: target}
	st, err := os.Lstat(overlay)
	if errors.Is(err, os.ErrNotExist) {
		if !standard {
			return nil, nil
		}
		return d, nil // record the raw base before the first writable boot
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errs.New(errs.PrecheckFailed, "实例的系统文件格式不受支持，不能开机").WithOutput(overlay)
	}
	info, err := s.QemuImgInfo(ctx, overlay)
	if err != nil {
		e := errs.WrapCause(errs.CodeOf(err), err, "无法读取实例的系统文件，不能开机：%s")
		e.Output = strings.TrimSpace(overlay + "\n" + e.Output)
		return nil, e
	}
	if info.BackingFilename == "" { // self-contained
		return nil, nil
	}
	d.Old = filepath.Clean(info.BackingFilename)
	if !filepath.IsAbs(d.Old) {
		d.Old = filepath.Join(filepath.Dir(overlay), d.Old)
	}
	d.VirtualSize = info.VirtualSize
	_, err = os.Stat(d.Old)
	d.Stale = errors.Is(err, os.ErrNotExist)
	if err != nil && !d.Stale {
		return nil, backingError(overlay, d.Old, target, err.Error())
	}
	managed := standard && info.Format == "qcow2" && info.BackingFilenameFmt == "raw" && info.VirtualSize > 0 && filepath.IsAbs(info.BackingFilename)
	role := filepath.Join(root.SystemImageDir, filepath.Base(target))
	if !managed || !strings.HasSuffix(strings.ToLower(d.Old), strings.ToLower(string(filepath.Separator)+role)) {
		if d.Stale {
			return nil, backingError(overlay, d.Old, target, "无法确认覆盖层格式或原后备路径")
		}
		return nil, nil // preserve working relative/custom chains
	}
	return d, nil
}

// Rebase a private copy: a failed or killed qemu-img must never damage the only
// copy of the installed bridge. Rename also leaves other hard links intact.
func (s BackingService) Rebase(ctx context.Context, repair Disk) error {
	source, err := host.OpenStableRead(repair.Overlay)
	if err != nil {
		return err
	}
	defer source.Close()
	fi, err := source.Stat()
	if err != nil {
		return err
	}
	// Only this instance's start lock owner uses this scratch name. A killed
	// copy/rebase can leave it behind; the original is intact until rename.
	path := repair.Overlay + ".modavd-rebase.tmp"
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() {
			return errs.New(errs.Internal, "无法修复实例磁盘，临时文件的位置已被其他内容占用").WithOutput(path)
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	free, err := host.DiskFree(filepath.Dir(repair.Overlay))
	if err != nil {
		return err
	}
	if free < uint64(fi.Size())+emudisk.CompactSpaceSlack {
		return errs.WithBootResult(
			errs.Newf(errs.PrecheckFailed, "修复实例磁盘需要 %s 空闲空间，目前只剩 %s", emudisk.GiB(fi.Size()+emudisk.CompactSpaceSlack), emudisk.GiB(int64(free))).WithOutput(repair.Overlay).WithAdvice("请腾出足够空间后再开机"),
			errs.BootResultPrecheckDisk)
	}
	tmp, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(path)
	_, err = io.Copy(tmp, cancelReader{ctx, source})
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	info, err := s.QemuImgInfo(ctx, path)
	if err != nil {
		return err
	}
	if filepath.Clean(info.BackingFilename) != repair.Old || info.Format != "qcow2" || info.BackingFilenameFmt != "raw" || info.VirtualSize != repair.VirtualSize {
		return errs.New(errs.PrecheckFailed, "修复期间实例磁盘发生变化，已停止修复").WithOutput(repair.Overlay).WithAdvice("请重新启动实例")
	}
	so, se, code, err := s.RunQemuImg(ctx, emudisk.DiskInfoTimeout, "rebase", "-u", "-f", "qcow2", "-F", "raw", "-b", repair.Target, path)
	if err != nil {
		return err
	}
	if code != 0 {
		return errs.New(errs.PrecheckFailed, "开机前无法更新实例引用的磁盘位置，没能识别原因").WithOutput(fmt.Sprintf("%s: qemu-img rebase (exit %d): %s", repair.Overlay, code, emudisk.QemuImgFail(so, se)))
	}
	if err := emudisk.SyncFile(path); err != nil {
		return err
	}
	if err := contract.CtxErr(ctx); err != nil {
		return err
	}
	source.Close() // Windows cannot replace an open file
	return host.MoveFileReplaceThrough(path, repair.Overlay)
}
