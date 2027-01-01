package sharedisk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/emu/disk"
	"modavd/internal/errs"
	"modavd/internal/root"
)

type RunImage func(context.Context, time.Duration, ...string) ([]byte, []byte, int, error)

// Volume is constructed only for an engine's own data disk while the caller
// holds the instance lifecycle locks. Never share key disks or system layers.
type Volume struct {
	Overlay, Local string
	Run            RunImage
	CopyBase       func(context.Context, string, string) error
	Free           func(string) (uint64, error)
	Progress       func(string, int, int)
	Warn           func(error)
}

func (v Volume) parent() string { return filepath.Dir(filepath.Dir(v.Overlay)) }
func (v Volume) report(step string, n, total int) {
	if v.Progress != nil {
		v.Progress(step, n, total)
	}
}

func (v Volume) command(ctx context.Context, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limit := 3 * time.Hour
	if args[0] == "info" || args[0] == "create" {
		limit = 2 * time.Minute
	}
	out, se, code, err := v.Run(ctx, limit, args...)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, errs.Newf(errs.PrecheckFailed, "共享数据盘操作失败（qemu-img %s，退出码 %d）", args[0], code).WithOutput(disk.QemuImgFail(out, se))
	}
	return out, nil
}

func (v Volume) check(ctx context.Context, path string) error {
	_, err := v.command(ctx, "check", "-q", "-f", "qcow2", path)
	return err
}

func (v Volume) info(ctx context.Context, path string, h imageHeader) (*disk.QemuImgInfoResult, error) {
	out, err := v.command(ctx, "info", "-f", "qcow2", "--output=json", path)
	if err != nil {
		return nil, err
	}
	i, err := disk.DecodeQemuImgInfo(out)
	if err != nil {
		return nil, err
	}
	if i.Format != "qcow2" || i.VirtualSize != h.size || i.BackingFilename != h.base || len(i.Snapshots) != 0 {
		return nil, errors.New("unexpected qcow2 structure")
	}
	return i, nil
}

// Only an existing input may have leaked (unreferenced) clusters. Never
// accept corruption, an incomplete report or an unhealthy staged output.
func (v Volume) checkSource(ctx context.Context, path string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	out, se, code, err := v.Run(ctx, 3*time.Hour, "check", "-f", "qcow2", "--output=json", path)
	if err != nil || code == 0 {
		return false, err
	}
	if code == 3 {
		var report struct {
			Format      string `json:"format"`
			Leaks       int64  `json:"leaks"`
			Corruptions int64  `json:"corruptions"`
			CheckErrors *int64 `json:"check-errors"`
		}
		if json.Unmarshal(out, &report) == nil && report.Format == "qcow2" &&
			report.Leaks > 0 && report.Corruptions == 0 && report.CheckErrors != nil && *report.CheckErrors == 0 {
			return true, nil
		}
	}
	return false, errs.Newf(errs.PrecheckFailed, "共享数据盘操作失败（qemu-img %s，退出码 %d）", "check", code).WithOutput(disk.QemuImgFail(out, se))
}

type sourceImage struct {
	imageHeader
	format                string
	seedLeaks, layerLeaks bool
}

// Validate both ends before following a reference. A standard local image is
// either raw (Next) or a self-contained qcow2 (SDK). No arbitrary chains.
func (v Volume) validate(ctx context.Context, id string) (sourceImage, error) {
	var src sourceImage
	if err := directory(filepath.Dir(v.Overlay)); err != nil {
		return src, err
	}
	if _, err := regular(v.Overlay); err != nil {
		return src, err
	}
	if _, err := regular(v.Local); err != nil {
		return src, err
	}
	if d, err := os.ReadDir(filepath.Join(filepath.Dir(v.Overlay), "snapshots")); len(d) > 0 || err != nil && !os.IsNotExist(err) {
		return src, errors.New("instance has snapshots or an inaccessible snapshots directory")
	}
	h, err := header(v.Overlay)
	src.imageHeader = h
	if err != nil {
		return src, err
	}
	if h.size%cluster != 0 || (id == "" && h.base != filepath.Base(v.Local) && h.base != v.Local) || (id != "" && h.base != backing(id)) {
		return src, errors.New("unexpected data disk backing or size")
	}
	format, err := localFormat(v.Local)
	if err != nil {
		return src, err
	}
	src.format = format
	if format == "qcow2" {
		if src.seedLeaks, err = v.checkSource(ctx, v.Local); err != nil {
			return src, err
		}
	}
	meta, err := v.info(ctx, v.Overlay, h)
	if err != nil {
		return src, err
	}
	want := format
	if id != "" {
		want = "qcow2"
	}
	if meta.BackingFilenameFmt != want {
		return src, errors.New("unexpected backing format")
	}
	src.layerLeaks, err = v.checkSource(ctx, v.Overlay)
	return src, err
}

func localFormat(path string) (string, error) {
	f, err := root.OpenShared(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var magic [4]byte
	if _, err = f.ReadAt(magic[:], 0); err != nil {
		return "", err
	}
	if string(magic[:]) != "QFI\xfb" {
		return "raw", nil
	}
	h, err := header(path)
	if err != nil {
		return "", err
	}
	if h.base != "" {
		return "", errors.New("local disk has a backing file")
	}
	return "qcow2", nil
}

func (v Volume) convertStandalone(ctx context.Context, from, to string, size int64) error {
	if _, err := v.command(ctx, "convert", "-f", "qcow2", "-O", "qcow2", "-o", "cluster_size=65536", from, to); err != nil {
		return err
	}
	h, err := header(to)
	if err != nil {
		return err
	}
	if h.base != "" || h.size != size {
		return errors.New("invalid standalone object")
	}
	return v.check(ctx, to)
}

func (v Volume) buildIndex(ctx context.Context, size int64, paths ...string) (*index, error) {
	v.report("hash", 0, 1)
	return v.scanImage(ctx, size, paths, true)
}

func (v Volume) scanImage(ctx context.Context, size int64, paths []string, allowDecode bool) (*index, error) {
	var files []*os.File
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		files = append(files, f)
	}
	out, err := v.command(ctx, "map", "-f", "qcow2", "--output=json", paths[0])
	if err != nil {
		return nil, err
	}
	runs, err := parseMap(out, size, files)
	if err == errEncoded && allowDecode {
		return v.indexEncoded(ctx, size, runs, paths)
	}
	if err != nil {
		return nil, err
	}
	return scan(ctx, size, runs, files, func(n, total int) { v.report("hash", n, total) })
}

// A private layer may have to materialize data from the shared object
// and mask non-zero clusters in the destination's old local seed.
// Account for both even when copying to a different volume.
func (v Volume) privateBacking(ctx context.Context, id, target, format string) (string, func() error, error) {
	obj, err := inspect(v.parent(), id)
	if err != nil {
		return "", nil, err
	}
	need, err := v.rebaseBytes(ctx, obj, target, format)
	if err != nil {
		return "", nil, err
	}
	if err := v.spaceAt(filepath.Dir(target), need); err != nil {
		// The two raw seeds cancel out only if their contents match.
		// Avoid comparing them on the normal, sufficient-space path.
		if format == "raw" && obj.Seed != "" && errs.DetailsOf(err)[errs.Reason] == "disk_space" &&
			equalRaw(ctx, target, obj.path(obj.Seed), obj.SeedLength) {
			runs, err := v.diskMap(ctx, v.Overlay, obj.Virtual, 3)
			if err != nil {
				return "", nil, err
			}
			var changed clusterCount
			for _, r := range runs {
				if r.Depth < 2 { // Includes explicit zeros masking raw data.
					changed.add(r.Start, r.Length)
				}
			}
			if err := v.spaceAt(filepath.Dir(target), changed.bytes); err != nil {
				return "", nil, err
			}
			return obj.path(obj.Seed), nil, nil
		}
		return "", nil, err
	}
	if format == "raw" {
		return v.rawBacking(ctx, obj, target, need)
	}
	return target, nil, nil
}

// makeLayer never writes to the input. With a different backing, safe rebase
// materializes only the differences (including zeros over non-zero clusters).
// qemu-img 2.12 resolves -b against cwd during rebase. Use an absolute path
// for the data transfer, then change just its spelling in the staged header.
func (v Volume) makeLayer(ctx context.Context, dest, rel, format string, size int64, identical bool, previous string) (result error) {
	target := filepath.Join(filepath.Dir(dest), filepath.FromSlash(rel))
	if !filepath.IsAbs(target) || filepath.IsAbs(rel) || strings.ContainsRune(rel, 0) {
		return errors.New("invalid layer paths")
	}
	initial, transfer := v.Overlay, target
	private := !identical && previous != "" && rel == filepath.Base(v.Local)
	if format == "raw" && !private {
		return errors.New("invalid raw backing transition")
	}
	if identical {
		initial = target
	} else if private {
		base, release, err := v.privateBacking(ctx, previous, target, format)
		if err != nil {
			return err
		}
		// Do not register a clone with a leftover temporary disk. Check
		// actual headroom again in case compressed clusters expanded.
		defer func() {
			if release != nil {
				if err := release(); err != nil {
					result = errors.Join(result, err)
				}
			}
			if result == nil {
				result = v.spaceAt(filepath.Dir(dest), 0)
			}
		}()
		transfer = base
	}
	if _, err := v.command(ctx, "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", initial, dest, strconv.FormatInt(size, 10)); err != nil {
		return err
	}
	if !identical {
		if _, err := v.command(ctx, "rebase", "-f", "qcow2", "-F", format, "-b", transfer, dest); err != nil {
			return err
		}
	}
	if _, err := v.command(ctx, "rebase", "-u", "-f", "qcow2", "-F", format, "-b", rel, dest); err != nil {
		return err
	}
	if err := os.Chmod(dest, 0600); err != nil {
		return err
	}
	if err := flush(dest); err != nil {
		return err
	}
	st, err := regular(dest)
	if err != nil {
		return err
	}
	info, err := v.info(ctx, dest, imageHeader{size: size, base: rel})
	if err != nil {
		return err
	}
	if info.BackingFilenameFmt != format {
		return errors.New("unexpected staged backing format")
	}
	if err := v.check(ctx, dest); err != nil {
		return err
	}
	v.report("compare", 0, 1)
	if _, err = v.command(ctx, "compare", "-q", "-f", "qcow2", "-F", "qcow2", v.Overlay, dest); err != nil {
		return err
	}
	return unchanged(dest, st)
}

// PrivateCopy reconstructs a normal, self-contained instance tree when a
// user asks for a full clone of an already shared instance. The destination's
// local backing has already been copied by the file planner.
func (v Volume) PrivateCopy(ctx context.Context, dest string) error {
	id, err := Current(v.Overlay)
	if err != nil {
		return err
	}
	if id == "" {
		return broken(errors.New("shared reference disappeared"))
	}
	src, err := v.validate(ctx, id)
	if err != nil {
		return failed(ctx, err)
	}
	if err = v.makeLayer(ctx, dest, filepath.Base(v.Local), src.format, src.size, false, id); err != nil {
		return failed(ctx, err)
	}
	return nil
}

// An error is always returned before replacing a live layer; an I/O error
// while syncing the final rename is handled separately by Commit.
func failed(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return errs.Wrap(errs.Canceled, ctx.Err(), "已取消共享数据盘操作")
	}
	var known *errs.Error
	if errors.As(err, &known) {
		return err
	}
	return errs.Wrap(errs.PrecheckFailed, err, fmt.Sprintf("无法处理数据盘，原盘已保留（%v）", err))
}

func (v Volume) space(bytes int64) error {
	return v.spaceAt(filepath.Dir(v.Overlay), bytes)
}

func (v Volume) spaceAt(dir string, bytes int64) error {
	free, err := v.Free(dir)
	if err != nil {
		return err
	}
	// The maximum data allocation plus L1/L2, refcounts, the block index
	// and the same reserve used by full clones.
	need := bytes + (bytes >> 6) + (64 << 20) + (2 << 30)
	if free < uint64(need) {
		return errs.WithDetail(errs.Newf(errs.PrecheckFailed, "共享数据盘操作需要约 %s 可用空间，当前只有 %s", disk.GiB(need), disk.GiB(int64(free))), errs.Reason, "disk_space")
	}
	return nil
}
