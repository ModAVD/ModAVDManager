package components

import (
	"compress/flate"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"modavd/internal/download"
	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// FrameGenRuntime is a vendor's runtime as the component list shows it.
type FrameGenRuntime struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	Ready         bool   `json:"ready"`
	DownloadBytes int64  `json:"download_bytes"`
	LicenseURL    string `json:"license_url"`
}

// FrameGenStatus: whether the window program has the feature at all, and the runtimes.
type FrameGenStatus struct {
	Supported bool              `json:"supported"`
	Runtimes  []FrameGenRuntime `json:"runtimes"`
}

// FrameGenResult is the result of FetchFrameGen.
type FrameGenResult struct {
	Root    string          `json:"root"`
	Skipped bool            `json:"skipped"`
	Runtime FrameGenRuntime `json:"runtime"`
}

// FrameGenState reads which runtimes r has.
func FrameGenState(r *root.Root) FrameGenStatus {
	st := FrameGenStatus{Supported: framegen.Supported(r.WindowProgramLayout().Exe()), Runtimes: []FrameGenRuntime{}}
	for _, rt := range framegen.Runtimes() {
		st.Runtimes = append(st.Runtimes, frameGenRuntime(r, rt))
	}
	return st
}

func frameGenRuntime(r *root.Root, rt framegen.Runtime) FrameGenRuntime {
	return FrameGenRuntime{ID: rt.ID, Name: rt.Name, Version: rt.Version, Ready: rt.Ready(rt.Path(r.SDK())),
		DownloadBytes: rt.DownloadBytes(), LicenseURL: rt.License}
}

const frameGenAttempts = 3

var (
	frameGenRuntimeOf = framegen.RuntimeOf // tests
	frameGenSupported = framegen.Supported
)

// FetchFrameGen downloads one vendor's runtime from the vendor's own release, checks every file against its pinned
// SHA-256 and puts it in sdk\framegen\<id>.
func FetchFrameGen(ctx context.Context, r *root.Root, id string, o Options) (*FrameGenResult, error) {
	if r == nil {
		return nil, errs.New(errs.NotFound, "找不到 ModAVD 根目录")
	}
	rt, ok := frameGenRuntimeOf(id)
	if !ok {
		return nil, errs.New(errs.InvalidArgument, "补帧组件只能是 fsr、xess 或 dlss")
	}
	if !frameGenSupported(r.WindowProgramLayout().Exe()) {
		return nil, errs.New(errs.Unsupported, "窗口程序不支持补帧，请更新 ModAVD")
	}
	if o.Log == nil {
		o.Log = logx.Nop()
	}
	f := &fetcher{r: r, o: o, sdk: r.SDK()}
	lock, err := f.lock()
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()
	target := rt.Path(f.sdk)
	if rt.Ready(target) {
		return &FrameGenResult{Root: r.Dir, Skipped: true, Runtime: frameGenRuntime(r, rt)}, nil
	}
	f.clearStaging()
	staging := filepath.Join(f.stagingRoot(), framegen.Dir)
	defer f.removeStaging(staging)
	out := filepath.Join(staging, rt.ID)
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法创建组件安装所需的临时文件夹").WithOutput(err.Error())
	}
	total := rt.DownloadBytes()
	need := total
	for _, file := range rt.Files {
		need += file.Size
	}
	if err := f.importSpace(need + 100<<20); err != nil {
		return nil, err
	}
	meter := newMeter(o.Progress, "downloading", rt.Name, total, 0)
	var done int64
	for _, file := range rt.Files {
		if err := f.frameGenFile(ctx, file, out, func(n int64) { meter.add(done + n) }); err != nil {
			if ctx.Err() != nil {
				return nil, canceled(ctx)
			}
			if errs.CodeOf(err) == errs.ComponentsRejected {
				return nil, err
			}
			return nil, errs.Wrap(errs.ComponentsUnavailable, err, "下载 "+rt.Name+" 组件失败").
				WithAdvice("请检查能否访问 GitHub，然后重试").WithOutput(file.Name + ": " + err.Error())
		}
		if file.Packed > 0 {
			done += file.Packed
		} else {
			done += file.Size
		}
	}
	meter.finish(total)
	if err := rt.WriteVersion(out); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法保存组件的版本信息").WithOutput(err.Error())
	}
	// an older version, or what is left of one: a window that has it open keeps the files until it closes
	if _, err := os.Lstat(target); err == nil {
		if err := moveComponent(target, filepath.Join(staging, "old")); err != nil {
			return nil, errs.Wrap(errs.Internal, err, "无法移开原有组件文件夹").WithOutput(err.Error())
		}
	}
	err = os.MkdirAll(filepath.Dir(target), 0o755)
	if err == nil {
		err = installComponent(out, target)
	}
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法将新组件移到安装位置").WithOutput(err.Error())
	}
	return &FrameGenResult{Root: r.Dir, Runtime: frameGenRuntime(r, rt)}, nil
}

// frameGenFile downloads one file into dir and checks it.
func (f *fetcher) frameGenFile(ctx context.Context, file framegen.File, dir string, progress func(int64)) error {
	path := filepath.Join(dir, file.Name)
	client := f.downloader()
	var err error
	for range frameGenAttempts {
		if file.Packed > 0 {
			err = unpackRemote(ctx, client, file, path, progress)
		} else {
			err = client.File(ctx, download.FileOptions{URL: file.URL, Path: path, Size: file.Size, Label: file.Name, Progress: progress})
		}
		var network *download.Error
		if err == nil || ctx.Err() != nil || !errors.As(err, &network) {
			break
		}
	}
	if err != nil {
		return err
	}
	if st, err := os.Stat(path); err != nil || st.Size() != file.Size || !archiveSHA256Matches(path, file.SHA256) {
		return importRejected(ImportReasonMismatch, "下载的文件大小或 SHA-256 不匹配：%s", file.Name)
	}
	return nil
}

// unpackRemote takes one deflated entry out of a zip on the server without downloading the rest of it.
func unpackRemote(ctx context.Context, client *download.Client, file framegen.File, path string, progress func(int64)) error {
	packed := path + ".part"
	defer os.Remove(packed)
	fh, err := os.Create(packed)
	if err != nil {
		return err
	}
	defer fh.Close()
	if err := client.RangeTo(ctx, file.URL, file.Offset, file.Packed, file.Total, file.Name, &counted{w: fh, report: progress}); err != nil {
		return err
	}
	if _, err := fh.Seek(0, io.SeekStart); err != nil {
		return err
	}
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	// one byte more than there should be, so that a longer one is noticed by its size
	_, err = io.Copy(out, io.LimitReader(flate.NewReader(fh), file.Size+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	var corrupt flate.CorruptInputError
	if errors.As(err, &corrupt) || errors.Is(err, io.ErrUnexpectedEOF) {
		return importRejected(ImportReasonMismatch, "下载的文件大小或 SHA-256 不匹配：%s", file.Name)
	}
	return err
}

type counted struct {
	w      io.Writer
	n      int64
	report func(int64)
}

func (c *counted) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	c.report(c.n)
	return n, err
}
