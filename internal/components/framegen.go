package components

import (
	"bufio"
	"compress/flate"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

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

// requireFrameGen refuses a host whose window program cannot add frames at all, before anything is read or written.
func requireFrameGen() error {
	if fetchPlatform.Capabilities().FrameGeneration {
		return nil
	}
	return errs.New(errs.Unsupported, "补帧仅支持 Windows")
}

// FetchFrameGen downloads one vendor's runtime from the vendor's own release, checks every file against its pinned
// SHA-256 and puts it in sdk\framegen\<id>.
func FetchFrameGen(ctx context.Context, r *root.Root, id string, o Options) (*FrameGenResult, error) {
	if err := requireFrameGen(); err != nil {
		return nil, err
	}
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
	if o.JSON && !o.AcceptLicense {
		return nil, frameGenNeedsLicense()
	}
	f.clearStaging()
	staging := filepath.Join(f.stagingRoot(), framegen.Dir)
	defer f.removeStaging(staging)
	out := filepath.Join(staging, rt.ID)
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法创建组件安装所需的临时文件夹").WithOutput(err.Error())
	}
	license, err := f.frameGenLicense(ctx, rt, out)
	if err != nil {
		return nil, err
	}
	if err := f.frameGenConsent(rt, license); err != nil {
		return nil, err
	}
	// Keep only pinned vendor bytes outside the disposable sdk staging tree.
	// Every retry still fetches the current terms before touching the cache.
	cache := filepath.Join(r.Dir, "downloads", framegen.Dir, rt.ID)
	total := rt.DownloadBytes()
	need := total
	for _, file := range rt.Files {
		// The retained bytes already occupy disk. Reserve the remaining
		// transfer, but still reserve every byte of the fresh staged file.
		transfer := file.Size
		if file.Packed > 0 {
			transfer = file.Packed
		}
		if st, err := os.Lstat(frameGenCachePath(cache, file)); err == nil && st.Mode().IsRegular() && st.Size() <= transfer {
			need -= st.Size()
		}
		need += file.Size
	}
	if err := f.importSpace(need + 100<<20); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法创建组件下载文件夹").WithOutput(err.Error())
	}
	meter := newMeter(o.Progress, "downloading", rt.Name, total, 0)
	var done, received int64
	for _, file := range rt.Files {
		if err := f.frameGenFile(ctx, file, out, frameGenCachePath(cache, file), func(n, delta int64) {
			received += delta
			meter.addTransferred(done+n, received)
		}); err != nil {
			return nil, frameGenError(ctx, err, "下载 "+rt.Name+" 组件失败", file.Name)
		}
		if file.Packed > 0 {
			done += file.Packed
		} else {
			done += file.Size
		}
	}
	meter.finishTransferred(total, received)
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
	for _, file := range rt.Files {
		_ = os.Remove(frameGenCachePath(cache, file))
	}
	_ = os.Remove(cache)
	_ = os.Remove(filepath.Dir(cache))
	return &FrameGenResult{Root: r.Dir, Runtime: frameGenRuntime(r, rt)}, nil
}

func frameGenError(ctx context.Context, err error, what, file string) error {
	if ctx.Err() != nil {
		return canceled(ctx)
	}
	if errs.CodeOf(err) == errs.ComponentsRejected {
		return err
	}
	return errs.Wrap(errs.ComponentsUnavailable, err, what).WithAdvice("请检查能否访问 GitHub，然后重试").WithOutput(file + ": " + err.Error())
}

// FrameGenLicense is the text of the vendor's terms for a runtime: what is agreed to before it is downloaded.
func FrameGenLicense(ctx context.Context, id string) (string, error) {
	if err := requireFrameGen(); err != nil {
		return "", err
	}
	rt, ok := frameGenRuntimeOf(id)
	if !ok {
		return "", errs.New(errs.InvalidArgument, "补帧组件只能是 fsr、xess 或 dlss")
	}
	dir, err := os.MkdirTemp("", "modavd-license-")
	if err != nil {
		return "", errs.Wrap(errs.Internal, err, "无法创建组件安装所需的临时文件夹").WithOutput(err.Error())
	}
	defer os.RemoveAll(dir)
	return (&fetcher{}).frameGenLicense(ctx, rt, dir)
}

// frameGenLicense downloads the terms into dir and joins them, each under its name when there are several.
func (f *fetcher) frameGenLicense(ctx context.Context, rt framegen.Runtime, dir string) (string, error) {
	var texts []string
	for _, file := range rt.Licenses {
		err := f.frameGenFile(ctx, file, dir, "", func(int64, int64) {})
		var b []byte
		if err == nil {
			b, err = os.ReadFile(filepath.Join(dir, file.Name))
		}
		if err != nil {
			return "", frameGenError(ctx, err, "无法获取 "+rt.Name+" 的许可协议", file.Name)
		}
		text := strings.TrimSpace(strings.ReplaceAll(licenseString(b), "\r\n", "\n"))
		if len(rt.Licenses) > 1 {
			text = "======== " + file.Name + " ========\n\n" + text
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n\n\n"), nil
}

// windows1252 is what the bytes 0x80 to 0x9F mean in Windows-1252, the encoding of NVIDIA's Reflex terms.
var windows1252 = []rune("€\u0081‚ƒ„…†‡ˆ‰Š‹Œ\u008dŽ\u008f\u0090‘’“”•–—˜™š›œ\u009džŸ")

func licenseString(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	out := make([]rune, len(b))
	for i, c := range b {
		out[i] = rune(c)
		if c >= 0x80 && c < 0xA0 {
			out[i] = windows1252[c-0x80]
		}
	}
	return string(out)
}

// frameGenConsent: nothing of the vendor's is downloaded before the user has agreed to its terms, in the manager
// (LicenseSHA256 is the text shown there), with --accept-license, or by answering y.
func (f *fetcher) frameGenConsent(rt framegen.Runtime, text string) error {
	if err := f.checkAgreedLicense(text); err != nil {
		return err
	}
	if f.o.LicenseSHA256 == "" {
		f.notice(text + "\n\n" + fmt.Sprintf("以上是 %s 的许可协议，组件由厂商提供、受这份协议约束，本项目不分发它们。", rt.Name) + "\n")
	}
	if f.o.AcceptLicense {
		return nil
	}
	if f.o.JSON || f.o.Input == nil {
		return frameGenNeedsLicense()
	}
	f.notice("是否同意这份许可协议？输入 y 并回车表示同意，直接回车或输入其他内容则退出：")
	answer, _ := bufio.NewReader(f.o.Input).ReadString('\n')
	if a := strings.TrimSpace(answer); !strings.EqualFold(a, "y") && !strings.EqualFold(a, "yes") {
		return errs.New(errs.LicenseDeclined, "没有同意许可协议，已退出，什么也没有下载")
	}
	return nil
}

func frameGenNeedsLicense() *errs.Error {
	return errs.New(errs.Usage, "下载补帧组件前必须同意厂商的许可协议").WithAdvice("先让用户看过并同意许可协议，再带 --accept-license 运行")
}

// RemoveFrameGen deletes a downloaded runtime. Instances that have chosen it open their window without added frames.
func RemoveFrameGen(r *root.Root, id string) error {
	if err := requireFrameGen(); err != nil {
		return err
	}
	if r == nil {
		return errs.New(errs.NotFound, "找不到 ModAVD 根目录")
	}
	rt, ok := frameGenRuntimeOf(id)
	if !ok {
		return errs.New(errs.InvalidArgument, "补帧组件只能是 fsr、xess 或 dlss")
	}
	lock, err := (&fetcher{r: r, sdk: r.SDK()}).lock()
	if err != nil {
		return err
	}
	defer lock.Unlock()
	err = framegen.Remove(r.SDK(), r.WindowProgramLayout().Dir, id)
	if errors.Is(err, framegen.ErrInUse) {
		return errs.Wrap(errs.Busy, err, rt.Name+" 正在使用，无法卸载").WithAdvice("请关闭使用它的模拟器窗口，然后重试").WithOutput(err.Error())
	}
	if err != nil {
		return errs.Wrap(errs.Internal, err, "无法卸载 "+rt.Name+" 组件").WithOutput(err.Error())
	}
	return nil
}

// A prefix belongs to the exact vendor URL, uncompressed pin and ZIP range.
// Changing any of those fields cannot pick up another asset's partial file.
func frameGenCachePath(cache string, file framegen.File) string {
	identity := fmt.Sprintf("%q:%q:%q:%d:%d:%d:%d", file.Name, file.URL, file.SHA256, file.Size, file.Offset, file.Packed, file.Total)
	return filepath.Join(cache, fmt.Sprintf("%x.part", sha256.Sum256([]byte(identity))))
}

// frameGenFile downloads one file into dir and checks it. cache is empty for
// licensing; runtime files may keep their pinned transfer after interruption.
// Progress reports completed bytes and the newly received bytes since its last call.
func (f *fetcher) frameGenFile(ctx context.Context, file framegen.File, dir, cache string, progress func(done, received int64)) error {
	path := filepath.Join(dir, file.Name)
	client := f.downloader()
	dest := path
	if cache != "" {
		dest = cache
		if st, err := os.Lstat(cache); err == nil && !st.Mode().IsRegular() {
			return fmt.Errorf("frame generation download cache is not a regular file: %s", cache)
		}
	}
	var err error
	for range frameGenAttempts {
		if file.Packed > 0 {
			err = unpackRemote(ctx, client, file, path, cache, progress)
		} else {
			var previous int64
			err = client.File(ctx, download.FileOptions{URL: file.URL, Path: dest, Size: file.Size, Label: file.Name,
				Start: func(offset int64, _ bool) { previous = offset },
				Progress: func(n int64) {
					delta := n - previous
					previous = n
					progress(n, delta)
				},
			})
		}
		var network *download.Error
		if err == nil || ctx.Err() != nil || !errors.As(err, &network) {
			break
		}
	}
	if err != nil {
		if cache != "" && errs.CodeOf(err) == errs.ComponentsRejected {
			_ = os.Remove(cache)
		}
		return err
	}
	if cache != "" && file.Packed == 0 {
		// Stage only this known file, never the cache directory or its neighbours.
		if err := copyFrameGen(ctx, dest, path, file.Size); err != nil {
			return err
		}
	}
	if st, err := os.Stat(path); err != nil || st.Size() != file.Size || !archiveSHA256Matches(path, file.SHA256) {
		if cache != "" {
			_ = os.Remove(cache)
		}
		return importRejected(ImportReasonMismatch, "下载的文件大小或 SHA-256 不匹配：%s", file.Name)
	}
	if cache != "" {
		if file.Packed > 0 {
			progress(file.Packed, 0)
		} else {
			progress(file.Size, 0)
		}
	}
	return nil
}

func copyFrameGen(ctx context.Context, from, to string, size int64) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(sdkFileReader{ctx, in}, size+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// unpackRemote takes one deflated entry out of a zip on the server without downloading the rest of it.
// A runtime cache keeps the validated range prefix; a temporary license never does.
func unpackRemote(ctx context.Context, client *download.Client, file framegen.File, path, packed string, progress func(done, received int64)) error {
	flags := os.O_CREATE | os.O_RDWR
	if packed == "" {
		packed = path + ".part"
		defer os.Remove(packed)
		flags |= os.O_TRUNC
	}
	fh, err := os.OpenFile(packed, flags, 0o644)
	if err != nil {
		return err
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		return err
	}
	offset := st.Size()
	if offset > file.Packed {
		offset = 0
		if err := fh.Truncate(0); err != nil {
			return err
		}
	}
	if offset < file.Packed {
		if _, err := fh.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		if err := client.RangeTo(ctx, file.URL, file.Offset+offset, file.Packed-offset, file.Total, file.Name, &counted{w: fh, n: offset, report: progress}); err != nil {
			// Keep a network interruption's new prefix; a malformed
			// response must not make it look like a completed range.
			var network *download.Error
			if errors.As(err, &network) && network.Kind != download.Network && network.Kind != download.Timeout {
				if terr := fh.Truncate(offset); terr != nil {
					return terr
				}
			}
			return err
		}
		if err := fh.Sync(); err != nil {
			return err
		}
	}
	if _, err := fh.Seek(0, io.SeekStart); err != nil {
		return err
	}
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	// one byte more than there should be, so that a longer one is noticed by its size
	reader := flate.NewReader(fh)
	defer reader.Close()
	_, err = io.Copy(out, io.LimitReader(sdkFileReader{ctx, reader}, file.Size+1))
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
	report func(int64, int64)
}

func (c *counted) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	c.report(c.n, int64(n))
	return n, err
}
