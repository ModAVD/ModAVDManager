package hostlaunch

// Per-instance plaintext userdata support for Windows Next Android 17 Google
// Play images. The stock image is never modified: a local full-image copy is
// generated with only the vendor fstab /data flags removed, then selected with
// the emulator's -system argument for instances whose metadata says "none".

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	dataEncryptionNoneImage = "system-img-data-none.img"
	dataEncryptionNoneMeta  = "system-img-data-none.json"
	dataEncryptionLock      = ".system-img-data-encryption.lock"
	dataEncryptionHeadroom  = 64 << 20
	dataEncryptionMaxLine   = 1 << 20
)

// The source hash is supplied by the component pin table, not duplicated here.
var dataEncryptionExpectedHash = func() string {
	return root.NextSystemImageComponent().UnpackedHashes["system.img"]
}

var dataEncryptionDiskFree = func(path string) (uint64, error) { return host.DiskFree(path) }
var dataEncryptionPlatformWindows = func() bool { return root.CurrentPlatform().Windows() }

const (
	dataEncryptionFileFlag = "fileencryption=aes-256-xts:aes-256-cts"
	dataEncryptionKeyFlag  = "keydirectory=/metadata/vold/metadata_encryption"
)

type dataEncryptionImageMeta struct {
	SourceSHA256     string `json:"source_sha256"`
	SourceSize       int64  `json:"source_size"`
	SourceMTimeNanos int64  `json:"source_mtime_nanos"`
	ImageSHA256      string `json:"image_sha256"`
	ImageSize        int64  `json:"image_size"`
	ImageMTimeNanos  int64  `json:"image_mtime_nanos"`
	// PatchedLineOffset and PatchedLineLength let a normal boot validate only
	// the one changed fstab line. Missing values make an old sidecar stale and
	// cause a safe regeneration instead of a full-image scan.
	PatchedLineOffset int64 `json:"patched_line_offset"`
	PatchedLineLength int64 `json:"patched_line_length"`
}

// DataEncryptionMode is the encryption setting of the instance the metadata belongs to.
func DataEncryptionMode(meta *jsonord.Obj) (string, error) {
	if meta == nil {
		return "encrypted", nil
	}
	v := meta.Get(avd.DataEncryptionKey)
	if v.Kind() == jsonord.Null {
		return "encrypted", nil
	}
	s, ok := v.Str()
	if !ok || (s != "" && s != avd.DataEncryptionNone) {
		return "", errs.New(errs.PrecheckFailed, "实例的数据盘加密设置无效").WithOutput(fmt.Sprintf("%s: expected %q or default", avd.DataEncryptionKey, avd.DataEncryptionNone))
	}
	if s == avd.DataEncryptionNone {
		return s, nil
	}
	return "encrypted", nil
}

func dataEncryptionSource(r *root.Root, in *avd.Instance) (string, error) {
	if in == nil || in.Engine != engine.Next || !in.NextPlay() || !dataEncryptionPlatformWindows() || in.Config == nil ||
		!strings.EqualFold(in.Config.Value("abi.type"), "x86_64") || !strings.EqualFold(in.Config.Value("hw.cpu.arch"), "x86_64") {
		return "", errs.New(errs.Unsupported, "只有 Windows 新引擎的安卓 17 Google Play 实例支持不加密的数据盘")
	}
	path := filepath.Join(r.RuntimeSDK(), filepath.Clean(in.Config.Value("image.sysdir.1")), "system.img")
	return path, nil
}

// SystemImages selects the system image for a Next launch in this root.
type SystemImages struct {
	Root *root.Root
	Log  *logx.Logger
}

// ApplyDataEncryptionSystemImage is the guarded launch boundary for the
// plaintext mode. A preparation error must abort the launch; never fall back
// to the stock image, which would silently re-enable encryption.
func (m SystemImages) ApplyDataEncryptionSystemImage(ctx context.Context, inst *avd.Instance, args []string) ([]string, error) {
	systemImage, err := m.dataEncryptionSystemImage(ctx, inst)
	if err != nil {
		return nil, err
	}
	if systemImage != "" {
		// The Next launcher consumes a raw full system image. This is inserted
		// only for dataEncryption=none; encrypted instances use the stock image.
		args = dataEncryptionLauncherArgs(args, systemImage)
	}
	return args, nil
}

func dataEncryptionLauncherArgs(args []string, systemImage string) []string {
	if systemImage == "" {
		return args
	}
	return InsertLauncherArgs(args, "-system", systemImage)
}

// dataEncryptionSystemImage returns a local patched image only for metadata
// dataEncryption=none. Legacy/encrypted instances keep the stock path and do
// not pay the full-image hash cost.
func (m SystemImages) dataEncryptionSystemImage(ctx context.Context, in *avd.Instance) (string, error) {
	meta, err := m.Root.ReadInstanceMeta(in.Index)
	if err != nil {
		return "", err
	}
	mode, err := DataEncryptionMode(meta)
	if err != nil {
		if errs.CodeOf(err) == errs.PrecheckFailed {
			return "", errs.WithBootResult(err, errs.BootResultPrecheckDataEncryption)
		}
		return "", err
	}
	if mode != avd.DataEncryptionNone {
		return "", nil
	}
	source, err := dataEncryptionSource(m.Root, in)
	if err != nil {
		return "", err
	}
	img, err := ensureDataEncryptionImageWithProgress(ctx, m.Root, source, func() {
		m.Log.Infof("实例 %d 正在准备不加密的 system.img 副本", in.Index)
	})
	if err != nil && errs.CodeOf(err) == errs.PrecheckFailed && errs.BootResultOf(err) == "" {
		return "", errs.WithBootResult(err, errs.BootResultPrecheckDataEncryption)
	}
	return img, err
}

func hashDataEncryptionFile(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 4<<20)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if errors.Is(readErr, io.EOF) {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if readErr != nil {
			return "", readErr
		}
	}
}

func validateDataEncryptionOriginal(ctx context.Context, path string) error {
	got, err := hashDataEncryptionFile(ctx, path)
	if err != nil {
		return errs.Wrap(errs.PrecheckFailed, err, "无法读取安卓系统镜像").WithOutput(err.Error())
	}
	if !strings.EqualFold(got, dataEncryptionExpectedHash()) {
		return errs.New(errs.PrecheckFailed, "原版安卓系统镜像未通过校验，无法使用不加密的数据盘").WithOutput(fmt.Sprintf("system.img SHA-256: expected %s, got %s", dataEncryptionExpectedHash(), got))
	}
	return nil
}

func waitDataEncryptionLock(ctx context.Context, path string) (*host.FileLock, error) {
	for {
		l, ok, err := host.TryLock(path)
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "无法取得准备系统文件所需的独占权限").WithOutput(err.Error())
		}
		if ok {
			return l, nil
		}
		t := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			if !t.Stop() {
				<-t.C
			}
			return nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消等待准备不加密数据盘所需的系统文件")
		case <-t.C:
		}
	}
}

func ensureDataEncryptionImage(ctx context.Context, r *root.Root, source string) (string, error) {
	return ensureDataEncryptionImageWithProgress(ctx, r, source, nil)
}

func ensureDataEncryptionImageWithProgress(ctx context.Context, r *root.Root, source string, progress func()) (string, error) {
	if err := os.MkdirAll(r.GuestPatchDir(), 0o755); err != nil {
		return "", errs.Wrap(errs.Internal, err, "无法创建存放系统文件副本的文件夹").WithOutput(err.Error())
	}
	sourceInfo, err := os.Stat(source)
	if err != nil || !sourceInfo.Mode().IsRegular() || sourceInfo.Size() <= 0 {
		if err == nil {
			err = errors.New("system.img is not a regular non-empty file")
		}
		return "", errs.Wrap(errs.PrecheckFailed, err, "无法读取安卓系统镜像的文件信息").WithOutput(err.Error())
	}
	l, err := waitDataEncryptionLock(ctx, filepath.Join(r.GuestPatchDir(), dataEncryptionLock))
	if err != nil {
		return "", err
	}
	defer l.Unlock()
	// The source can be replaced while another process held the generation
	// lock. Re-stat after acquiring it so the sidecar and copy always describe
	// the current pinned image.
	sourceInfo, err = os.Stat(source)
	if err != nil || !sourceInfo.Mode().IsRegular() || sourceInfo.Size() <= 0 {
		if err == nil {
			err = errors.New("system.img 不是非空的普通文件")
		}
		return "", errs.Wrap(errs.PrecheckFailed, err, "无法读取安卓系统镜像的文件信息").WithOutput(err.Error())
	}
	dst := filepath.Join(r.GuestPatchDir(), dataEncryptionNoneImage)
	metaPath := filepath.Join(r.GuestPatchDir(), dataEncryptionNoneMeta)
	if err := cleanupDataEncryptionTempFiles(r.GuestPatchDir()); err != nil {
		return "", errs.Wrap(errs.Internal, err, "无法清理上次准备系统镜像留下的临时文件").WithOutput(err.Error())
	}
	if ok, err := validDataEncryptionImage(ctx, sourceInfo, dst, metaPath); err != nil {
		return "", err
	} else if ok {
		return dst, nil
	}
	// The old copy cannot be used (usually because the pinned image changed).
	// Remove it while holding the generation lock so its space is available to
	// the free-space check and a failed regeneration does not strand 2.7 GiB.
	if err := removeDataEncryptionImage(dst, metaPath); err != nil {
		return "", errs.Wrap(errs.Internal, err, "无法清理已失效的系统镜像副本").WithOutput(err.Error())
	}
	if progress != nil {
		progress()
	}
	free, err := dataEncryptionDiskFree(r.GuestPatchDir())
	if err != nil {
		return "", errs.Wrap(errs.PrecheckFailed, err, "无法检查准备系统镜像所需的可用磁盘空间").WithOutput(err.Error())
	}
	want := uint64(sourceInfo.Size()) + dataEncryptionHeadroom
	if free < want {
		return "", errs.Newf(errs.PrecheckFailed, "准备不加密的数据盘需要 %.1f GB 可用空间，电脑磁盘只剩 %.1f GB", float64(want)/(1<<30), float64(free)/(1<<30))
	}
	result, err := patchDataEncryptionImage(ctx, source, dst)
	if err != nil {
		return "", err
	}
	imageInfo, err := os.Stat(dst)
	if err != nil {
		_ = removeDataEncryptionImage(dst, metaPath)
		return "", errs.Wrap(errs.Internal, err, "无法读取新系统镜像的文件信息").WithOutput(err.Error())
	}
	meta := dataEncryptionImageMeta{
		SourceSHA256: result.SourceSHA256, SourceSize: sourceInfo.Size(), SourceMTimeNanos: sourceInfo.ModTime().UnixNano(),
		ImageSHA256: result.ImageSHA256, ImageSize: imageInfo.Size(), ImageMTimeNanos: imageInfo.ModTime().UnixNano(),
		PatchedLineOffset: result.PatchedLineOffset, PatchedLineLength: result.PatchedLineLength,
	}
	data, _ := json.Marshal(meta)
	tmp, err := os.CreateTemp(r.GuestPatchDir(), ".system-img-data-none-meta-*")
	if err != nil {
		_ = os.Remove(dst)
		return "", errs.Wrap(errs.Internal, err, "无法创建系统镜像副本的记录").WithOutput(err.Error())
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(dst)
		return "", errs.Wrap(errs.Internal, err, "无法写入系统镜像副本的记录").WithOutput(err.Error())
	}
	if err := root.ReplaceWithRetry(tmpName, metaPath); err != nil {
		_ = os.Remove(dst)
		return "", errs.Wrap(errs.Internal, err, "无法替换系统镜像副本的记录").WithOutput(err.Error())
	}
	return dst, nil
}

func cleanupDataEncryptionTempFiles(dir string) error {
	for _, pattern := range []string{".system-img-data-none-*"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			return err
		}
		for _, path := range matches {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func removeDataEncryptionImage(imagePath, metaPath string) error {
	for _, path := range []string{imagePath, metaPath} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func validDataEncryptionImage(ctx context.Context, sourceInfo os.FileInfo, imagePath, metaPath string) (bool, error) {
	b, err := os.ReadFile(metaPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法读取系统镜像副本的记录").WithOutput(err.Error())
	}
	var meta dataEncryptionImageMeta
	if json.Unmarshal(b, &meta) != nil || meta.SourceSHA256 != dataEncryptionExpectedHash() || meta.SourceSize != sourceInfo.Size() || meta.SourceMTimeNanos != sourceInfo.ModTime().UnixNano() {
		return false, nil
	}
	imageInfo, err := os.Stat(imagePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, errs.Wrap(errs.Internal, err, "无法读取系统镜像副本的文件信息").WithOutput(err.Error())
	}
	if imageInfo.Size() != meta.ImageSize || imageInfo.ModTime().UnixNano() != meta.ImageMTimeNanos || meta.ImageSHA256 == "" || meta.PatchedLineOffset < 0 || meta.PatchedLineLength <= 0 || meta.PatchedLineOffset+meta.PatchedLineLength > imageInfo.Size() {
		return false, nil
	}
	return validateDataEncryptionPatchedLine(ctx, imagePath, meta.PatchedLineOffset, meta.PatchedLineLength), nil
}

func validateDataEncryptionPatchedLine(ctx context.Context, path string, offset, length int64) bool {
	if offset < 0 || length <= 0 || length > dataEncryptionMaxLine {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := ctx.Err(); err != nil {
		return false
	}
	line := make([]byte, length)
	if _, err := f.ReadAt(line, offset); err != nil {
		return false
	}
	body := bytes.TrimSuffix(line, []byte{'\n'})
	body = bytes.TrimSuffix(body, []byte{'\r'})
	return bytes.HasPrefix(body, []byte("/dev/block/vdc   /data")) &&
		!bytes.Contains(body, []byte(dataEncryptionFileFlag)) &&
		!bytes.Contains(body, []byte(dataEncryptionKeyFlag))
}

func CleanupDataEncryptionImageIfUnused(r *root.Root) error {
	instances, err := avd.List(r)
	if err != nil {
		return err
	}
	for _, in := range instances {
		meta, err := r.ReadInstanceMeta(in.Index)
		if err == nil {
			mode, _ := DataEncryptionMode(meta)
			if mode == avd.DataEncryptionNone {
				return nil
			}
		}
	}
	l, ok, err := host.TryLock(filepath.Join(r.GuestPatchDir(), dataEncryptionLock))
	if err != nil || !ok {
		return err
	}
	defer l.Unlock()
	for _, name := range []string{dataEncryptionNoneImage, dataEncryptionNoneMeta} {
		if err := os.Remove(filepath.Join(r.GuestPatchDir(), name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func patchDataEncryptionLine(body []byte) ([]byte, bool, error) {
	if !bytes.Contains(body, []byte("/dev/block/vdc   /data")) {
		return body, false, nil
	}
	if !bytes.Contains(body, []byte(dataEncryptionFileFlag)) || !bytes.Contains(body, []byte(dataEncryptionKeyFlag)) {
		return nil, false, errs.New(errs.PrecheckFailed, "安卓系统镜像的格式不符合要求，无法准备不加密的数据盘").WithOutput("missing /data fstab encryption flags")
	}
	patched := bytes.Replace(body, []byte(","+dataEncryptionFileFlag), nil, 1)
	patched = bytes.Replace(patched, []byte(","+dataEncryptionKeyFlag), nil, 1)
	// Contains checks above are not enough: a malformed line may contain a flag
	// without the comma separator we expect to remove. Never write a copy that
	// still carries either encryption option.
	if bytes.Contains(patched, []byte(dataEncryptionFileFlag)) || bytes.Contains(patched, []byte(dataEncryptionKeyFlag)) {
		return nil, false, errs.New(errs.PrecheckFailed, "安卓系统镜像的格式不符合要求，无法准备不加密的数据盘").WithOutput("unexpected remaining /data fstab encryption flags")
	}
	if len(patched) > len(body) {
		return nil, false, errs.New(errs.PrecheckFailed, "安卓系统镜像的格式不符合要求，无法准备不加密的数据盘").WithOutput("/data fstab replacement exceeds line length")
	}
	patched = append(patched, bytes.Repeat([]byte{' '}, len(body)-len(patched))...)
	return patched, true, nil
}

type dataEncryptionPatchResult struct {
	SourceSHA256      string
	ImageSHA256       string
	PatchedLineOffset int64
	PatchedLineLength int64
}

func patchDataEncryptionImage(ctx context.Context, source, dst string) (dataEncryptionPatchResult, error) {
	in, err := os.Open(source)
	if err != nil {
		return dataEncryptionPatchResult{}, errs.Wrap(errs.PrecheckFailed, err, "无法打开安卓系统镜像").WithOutput(err.Error())
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".system-img-data-none-*")
	if err != nil {
		return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "无法创建临时系统镜像").WithOutput(err.Error())
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	// Only the fstab match needs line boundaries. Binary images contain
	// millions of newlines. Hash and write in blocks on both sides of the
	// scanner instead of issuing a disk write for each fragment.
	sourceHash, imageHash := sha256.New(), sha256.New()
	rd := bufio.NewReaderSize(io.TeeReader(in, sourceHash), 1<<20)
	out := bufio.NewWriterSize(io.MultiWriter(tmp, imageHash), 1<<20)
	var matches int
	var sourceOffset int64
	var targetOffset, targetLength int64 = -1, 0
	lineStart := true
	process := func(original []byte) error {
		output := original
		body, ending := original, []byte{}
		if original[len(original)-1] == '\n' {
			body, ending = original[:len(original)-1], original[len(original)-1:]
			if len(body) > 0 && body[len(body)-1] == '\r' {
				body, ending = body[:len(body)-1], original[len(original)-2:]
			}
		}
		patched, matched, patchErr := patchDataEncryptionLine(body)
		if patchErr != nil {
			return patchErr
		}
		if matched {
			matches++
			if targetOffset < 0 {
				targetOffset, targetLength = sourceOffset, int64(len(original))
			}
			output = append(patched, ending...)
		}
		_, err := out.Write(output)
		sourceOffset += int64(len(original))
		return err
	}
	for {
		chunk, readErr := rd.ReadSlice('\n')
		if len(chunk) > 0 {
			if lineStart && bytes.HasPrefix(chunk, []byte("/dev/block/vdc   /data")) {
				line := append([]byte(nil), chunk...)
				for readErr == bufio.ErrBufferFull {
					if len(line) > dataEncryptionMaxLine {
						_ = tmp.Close()
						return dataEncryptionPatchResult{}, errs.New(errs.PrecheckFailed, "安卓系统镜像的格式不符合要求，无法准备不加密的数据盘").WithOutput("/data fstab target line too long")
					}
					more, nextErr := rd.ReadSlice('\n')
					line = append(line, more...)
					readErr = nextErr
				}
				if err := process(line); err != nil {
					_ = tmp.Close()
					if errs.CodeOf(err) == errs.PrecheckFailed {
						return dataEncryptionPatchResult{}, err
					}
					return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "无法写入临时系统镜像").WithOutput(err.Error())
				}
				lineStart = len(line) > 0 && line[len(line)-1] == '\n'
			} else {
				if _, err := out.Write(chunk); err != nil {
					_ = tmp.Close()
					return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "无法写入临时系统镜像").WithOutput(err.Error())
				}
				sourceOffset += int64(len(chunk))
				lineStart = chunk[len(chunk)-1] == '\n'
			}
		}
		if errors.Is(readErr, io.EOF) {
			if err := ctx.Err(); err != nil {
				_ = tmp.Close()
				return dataEncryptionPatchResult{}, err
			}
			break
		}
		if readErr != bufio.ErrBufferFull && readErr != nil {
			_ = tmp.Close()
			return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, readErr, "无法读取安卓系统镜像").WithOutput(readErr.Error())
		}
		if err := ctx.Err(); err != nil {
			_ = tmp.Close()
			return dataEncryptionPatchResult{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		_ = tmp.Close()
		return dataEncryptionPatchResult{}, err
	}
	if matches != 1 {
		_ = tmp.Close()
		return dataEncryptionPatchResult{}, errs.New(errs.PrecheckFailed, "安卓系统镜像的格式不符合要求，无法准备不加密的数据盘").WithOutput(fmt.Sprintf("system.img: expected one /data fstab entry, got %d", matches))
	}
	if err := out.Flush(); err != nil {
		_ = tmp.Close()
		return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "无法写入临时系统镜像").WithOutput(err.Error())
	}
	sourceSHA, imageSHA := hex.EncodeToString(sourceHash.Sum(nil)), hex.EncodeToString(imageHash.Sum(nil))
	if !strings.EqualFold(sourceSHA, dataEncryptionExpectedHash()) {
		_ = tmp.Close()
		return dataEncryptionPatchResult{}, errs.New(errs.PrecheckFailed, "原版安卓系统镜像未通过校验，无法使用不加密的数据盘").WithOutput(fmt.Sprintf("system.img SHA-256: expected %s, got %s", dataEncryptionExpectedHash(), sourceSHA))
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "无法确认临时系统镜像已写入磁盘").WithOutput(err.Error())
	}
	if err := tmp.Close(); err != nil {
		return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "无法关闭临时系统镜像文件").WithOutput(err.Error())
	}
	if err := root.ReplaceWithRetry(tmpName, dst); err != nil {
		return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "无法替换已准备的系统镜像副本").WithOutput(err.Error())
	}
	return dataEncryptionPatchResult{SourceSHA256: sourceSHA, ImageSHA256: imageSHA, PatchedLineOffset: targetOffset, PatchedLineLength: targetLength}, nil
}
