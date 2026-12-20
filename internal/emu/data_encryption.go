package emu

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
}

func dataEncryptionMode(meta *jsonord.Obj) (string, error) {
	if meta == nil {
		return "encrypted", nil
	}
	v := meta.Get(avd.DataEncryptionKey)
	if v.Kind() == jsonord.Null {
		return "encrypted", nil
	}
	s, ok := v.Str()
	if !ok || (s != "" && s != avd.DataEncryptionNone) {
		return "", errs.Newf(errs.PrecheckFailed, "%s has unsupported value; only %q is accepted", avd.DataEncryptionKey, avd.DataEncryptionNone)
	}
	if s == avd.DataEncryptionNone {
		return s, nil
	}
	return "encrypted", nil
}

func dataEncryptionSource(r *root.Root, in *avd.Instance) (string, error) {
	if in == nil || in.Engine != engine.Next || !in.NextPlay() || !root.CurrentPlatform().Windows() {
		return "", errs.New(errs.Unsupported, "plaintext /data is supported only for Windows Next Android 17 Google Play instances")
	}
	path := filepath.Join(r.RuntimeSDK(), filepath.Clean(in.Config.Value("image.sysdir.1")), "system.img")
	return path, nil
}

// dataEncryptionSystemImage returns a local patched image only for metadata
// dataEncryption=none. Legacy/encrypted instances keep the stock path and do
// not pay the full-image hash cost.
func (m *Manager) dataEncryptionSystemImage(ctx context.Context, in *avd.Instance) (string, error) {
	meta, err := m.Root.ReadInstanceMeta(in.Index)
	if err != nil {
		return "", err
	}
	mode, err := dataEncryptionMode(meta)
	if err != nil {
		return "", err
	}
	if mode != avd.DataEncryptionNone {
		_ = cleanupDataEncryptionImageIfUnused(m.Root)
		return "", nil
	}
	source, err := dataEncryptionSource(m.Root, in)
	if err != nil {
		return "", err
	}
	return ensureDataEncryptionImage(ctx, m.Root, source)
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
		return errs.Wrap(errs.PrecheckFailed, err, "cannot read system.img")
	}
	if !strings.EqualFold(got, dataEncryptionExpectedHash()) {
		return errs.Newf(errs.PrecheckFailed, "system.img hash mismatch: expected %s, got %s; refusing plaintext mode", dataEncryptionExpectedHash(), got)
	}
	return nil
}

func waitDataEncryptionLock(ctx context.Context, path string) (*host.FileLock, error) {
	for {
		l, ok, err := host.TryLock(path)
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "cannot lock guest patch directory")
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
			return nil, errs.Wrap(errs.Canceled, ctx.Err(), "waiting for plaintext system.img generation")
		case <-t.C:
		}
	}
}

func ensureDataEncryptionImage(ctx context.Context, r *root.Root, source string) (string, error) {
	if err := os.MkdirAll(r.GuestPatchDir(), 0o755); err != nil {
		return "", errs.Wrap(errs.Internal, err, "cannot create guest patch directory")
	}
	sourceInfo, err := os.Stat(source)
	if err != nil || !sourceInfo.Mode().IsRegular() || sourceInfo.Size() <= 0 {
		if err == nil {
			err = errors.New("system.img is not a regular non-empty file")
		}
		return "", errs.Wrap(errs.PrecheckFailed, err, "cannot stat system.img")
	}
	l, err := waitDataEncryptionLock(ctx, filepath.Join(r.GuestPatchDir(), dataEncryptionLock))
	if err != nil {
		return "", err
	}
	defer l.Unlock()
	dst := filepath.Join(r.GuestPatchDir(), dataEncryptionNoneImage)
	metaPath := filepath.Join(r.GuestPatchDir(), dataEncryptionNoneMeta)
	if ok, err := validDataEncryptionImage(ctx, sourceInfo, dst, metaPath); err != nil {
		return "", err
	} else if ok {
		return dst, nil
	}
	free, err := dataEncryptionDiskFree(r.GuestPatchDir())
	if err != nil {
		return "", errs.Wrap(errs.PrecheckFailed, err, "cannot check free space for patched system.img")
	}
	want := uint64(sourceInfo.Size()) + dataEncryptionHeadroom
	if free < want {
		return "", errs.Newf(errs.PrecheckFailed, "not enough free space for patched system.img: need %d bytes, have %d", want, free)
	}
	result, err := patchDataEncryptionImage(ctx, source, dst)
	if err != nil {
		return "", err
	}
	imageInfo, err := os.Stat(dst)
	if err != nil {
		return "", errs.Wrap(errs.Internal, err, "cannot stat patched system.img")
	}
	meta := dataEncryptionImageMeta{SourceSHA256: result.SourceSHA256, SourceSize: sourceInfo.Size(), SourceMTimeNanos: sourceInfo.ModTime().UnixNano(), ImageSHA256: result.ImageSHA256, ImageSize: imageInfo.Size(), ImageMTimeNanos: imageInfo.ModTime().UnixNano()}
	data, _ := json.Marshal(meta)
	tmp, err := os.CreateTemp(r.GuestPatchDir(), ".system-img-data-none-meta-*")
	if err != nil {
		return "", errs.Wrap(errs.Internal, err, "cannot create patched image metadata")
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
		return "", errs.Wrap(errs.Internal, err, "cannot write patched image metadata")
	}
	if err := root.ReplaceWithRetry(tmpName, metaPath); err != nil {
		return "", errs.Wrap(errs.Internal, err, "cannot atomically replace patched image metadata")
	}
	return dst, nil
}

func validDataEncryptionImage(ctx context.Context, sourceInfo os.FileInfo, imagePath, metaPath string) (bool, error) {
	b, err := os.ReadFile(metaPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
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
		return false, err
	}
	if imageInfo.Size() != meta.ImageSize || imageInfo.ModTime().UnixNano() != meta.ImageMTimeNanos || meta.ImageSHA256 == "" {
		return false, nil
	}
	return validateDataEncryptionPatchedLine(ctx, imagePath), nil
}

func validateDataEncryptionPatchedLine(ctx context.Context, path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	rd := bufio.NewReaderSize(f, 1<<20)
	matches := 0
	lineStart := true
	for {
		chunk, readErr := rd.ReadSlice('\n')
		if len(chunk) > 0 {
			if lineStart && bytes.HasPrefix(chunk, []byte("/dev/block/vdc   /data")) {
				body := chunk
				if body[len(body)-1] == '\n' {
					body = body[:len(body)-1]
					if len(body) > 0 && body[len(body)-1] == '\r' {
						body = body[:len(body)-1]
					}
				}
				matches++
				if bytes.Contains(body, []byte(dataEncryptionFileFlag)) || bytes.Contains(body, []byte(dataEncryptionKeyFlag)) {
					return false
				}
			}
			lineStart = chunk[len(chunk)-1] == '\n'
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != bufio.ErrBufferFull && readErr != nil || ctx.Err() != nil {
			return false
		}
	}
	return matches == 1
}

func cleanupDataEncryptionImageIfUnused(r *root.Root) error {
	instances, err := avd.List(r)
	if err != nil {
		return err
	}
	for _, in := range instances {
		meta, err := r.ReadInstanceMeta(in.Index)
		if err == nil {
			mode, _ := dataEncryptionMode(meta)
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
		return nil, false, errs.New(errs.PrecheckFailed, "system.img /data fstab line is missing an expected encryption flag")
	}
	patched := bytes.Replace(body, []byte(","+dataEncryptionFileFlag), nil, 1)
	patched = bytes.Replace(patched, []byte(","+dataEncryptionKeyFlag), nil, 1)
	if len(patched) > len(body) {
		return nil, false, errs.New(errs.PrecheckFailed, "system.img /data fstab replacement would change line length")
	}
	patched = append(patched, bytes.Repeat([]byte{' '}, len(body)-len(patched))...)
	return patched, true, nil
}

type dataEncryptionPatchResult struct {
	SourceSHA256 string
	ImageSHA256  string
}

func patchDataEncryptionImage(ctx context.Context, source, dst string) (dataEncryptionPatchResult, error) {
	in, err := os.Open(source)
	if err != nil {
		return dataEncryptionPatchResult{}, errs.Wrap(errs.PrecheckFailed, err, "cannot open system.img")
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".system-img-data-none-*")
	if err != nil {
		return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "cannot create temporary system.img")
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	rd := bufio.NewReaderSize(in, 1<<20)
	sourceHash, imageHash := sha256.New(), sha256.New()
	var matches int
	lineStart := true
	process := func(original []byte) error {
		_, _ = sourceHash.Write(original)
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
			output = append(patched, ending...)
		}
		_, _ = imageHash.Write(output)
		_, err := tmp.Write(output)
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
						return dataEncryptionPatchResult{}, errs.New(errs.PrecheckFailed, "system.img contains an excessively long target line")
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
					return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "cannot write temporary system.img")
				}
				lineStart = len(line) > 0 && line[len(line)-1] == '\n'
			} else {
				_, _ = sourceHash.Write(chunk)
				_, _ = imageHash.Write(chunk)
				if _, err := tmp.Write(chunk); err != nil {
					_ = tmp.Close()
					return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "cannot write temporary system.img")
				}
				lineStart = chunk[len(chunk)-1] == '\n'
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != bufio.ErrBufferFull && readErr != nil {
			_ = tmp.Close()
			return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, readErr, "cannot read system.img")
		}
		if err := ctx.Err(); err != nil {
			_ = tmp.Close()
			return dataEncryptionPatchResult{}, err
		}
	}
	if matches != 1 {
		_ = tmp.Close()
		return dataEncryptionPatchResult{}, errs.Newf(errs.PrecheckFailed, "system.img /data fstab target matched %d lines; exactly one is required", matches)
	}
	sourceSHA, imageSHA := hex.EncodeToString(sourceHash.Sum(nil)), hex.EncodeToString(imageHash.Sum(nil))
	if !strings.EqualFold(sourceSHA, dataEncryptionExpectedHash()) {
		_ = tmp.Close()
		return dataEncryptionPatchResult{}, errs.Newf(errs.PrecheckFailed, "source system.img hash mismatch: expected %s, got %s; refusing plaintext mode", dataEncryptionExpectedHash(), sourceSHA)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return dataEncryptionPatchResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return dataEncryptionPatchResult{}, err
	}
	if err := root.ReplaceWithRetry(tmpName, dst); err != nil {
		return dataEncryptionPatchResult{}, errs.Wrap(errs.Internal, err, "cannot atomically replace patched system.img")
	}
	return dataEncryptionPatchResult{SourceSHA256: sourceSHA, ImageSHA256: imageSHA}, nil
}
