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
	// This is the pinned API 37 Google Play x86_64 system.img shipped by the
	// component table. A mismatch is fatal; never silently boot the wrong mode.
	dataEncryptionOriginalSHA256 = "11efb3b1510ec16445a41366d539541ac830c14ba3e7f7d44926370e3c02ec62"
)

const (
	dataEncryptionFileFlag = "fileencryption=aes-256-xts:aes-256-cts"
	dataEncryptionKeyFlag  = "keydirectory=/metadata/vold/metadata_encryption"
)

type dataEncryptionImageMeta struct {
	SourceSHA256 string `json:"source_sha256"`
	ImageSHA256  string `json:"image_sha256"`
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
		return "", nil
	}
	source, err := dataEncryptionSource(m.Root, in)
	if err != nil {
		return "", err
	}
	if err := validateDataEncryptionOriginal(ctx, source); err != nil {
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
	if !strings.EqualFold(got, dataEncryptionOriginalSHA256) {
		return errs.Newf(errs.PrecheckFailed, "system.img hash mismatch: expected %s, got %s; refusing plaintext mode", dataEncryptionOriginalSHA256, got)
	}
	return nil
}

func ensureDataEncryptionImage(ctx context.Context, r *root.Root, source string) (string, error) {
	if err := os.MkdirAll(r.GuestPatchDir(), 0o755); err != nil {
		return "", errs.Wrap(errs.Internal, err, "cannot create guest patch directory")
	}
	lockPath := filepath.Join(r.GuestPatchDir(), dataEncryptionLock)
	l, ok, err := host.TryLock(lockPath)
	if err != nil {
		return "", errs.Wrap(errs.Internal, err, "cannot lock guest patch directory")
	}
	if !ok {
		return "", errs.New(errs.Busy, "another process is preparing the plaintext system.img; retry later")
	}
	defer l.Unlock()
	dst := filepath.Join(r.GuestPatchDir(), dataEncryptionNoneImage)
	metaPath := filepath.Join(r.GuestPatchDir(), dataEncryptionNoneMeta)
	if ok, err := validDataEncryptionImage(ctx, dst, metaPath); err != nil {
		return "", err
	} else if ok {
		return dst, nil
	}
	if err := patchDataEncryptionImage(ctx, source, dst); err != nil {
		return "", err
	}
	imageHash, err := hashDataEncryptionFile(ctx, dst)
	if err != nil {
		return "", errs.Wrap(errs.Internal, err, "cannot hash patched system.img")
	}
	meta := dataEncryptionImageMeta{SourceSHA256: dataEncryptionOriginalSHA256, ImageSHA256: imageHash}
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

func validDataEncryptionImage(ctx context.Context, imagePath, metaPath string) (bool, error) {
	b, err := os.ReadFile(metaPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var meta dataEncryptionImageMeta
	if json.Unmarshal(b, &meta) != nil || meta.SourceSHA256 != dataEncryptionOriginalSHA256 {
		return false, nil
	}
	if _, err := os.Stat(imagePath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	h, err := hashDataEncryptionFile(ctx, imagePath)
	if err != nil {
		return false, err
	}
	if !strings.EqualFold(h, meta.ImageSHA256) || h == dataEncryptionOriginalSHA256 {
		return false, nil
	}
	return true, nil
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

func patchDataEncryptionImage(ctx context.Context, source, dst string) error {
	in, err := os.Open(source)
	if err != nil {
		return errs.Wrap(errs.PrecheckFailed, err, "cannot open system.img")
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".system-img-data-none-*")
	if err != nil {
		return errs.Wrap(errs.Internal, err, "cannot create temporary system.img")
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	rd := bufio.NewReaderSize(in, 1<<20)
	sourceHash := sha256.New()
	var matches int
	for {
		if err := ctx.Err(); err != nil {
			_ = tmp.Close()
			return err
		}
		line, readErr := rd.ReadBytes('\n')
		if len(line) != 0 {
			_, _ = sourceHash.Write(line)
			body, ending := line, []byte{}
			if line[len(line)-1] == '\n' {
				body, ending = line[:len(line)-1], line[len(line)-1:]
				if len(body) > 0 && body[len(body)-1] == '\r' {
					body, ending = body[:len(body)-1], line[len(line)-2:]
				}
			}
			if patched, matched, patchErr := patchDataEncryptionLine(body); patchErr != nil {
				_ = tmp.Close()
				return patchErr
			} else if matched {
				matches++
				line = append(patched, ending...)
			}
			if _, err := tmp.Write(line); err != nil {
				_ = tmp.Close()
				return errs.Wrap(errs.Internal, err, "cannot write temporary system.img")
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = tmp.Close()
			return errs.Wrap(errs.Internal, readErr, "cannot read system.img")
		}
	}
	if matches != 1 {
		_ = tmp.Close()
		return errs.Newf(errs.PrecheckFailed, "system.img /data fstab target matched %d lines; exactly one is required", matches)
	}
	if got := hex.EncodeToString(sourceHash.Sum(nil)); !strings.EqualFold(got, dataEncryptionOriginalSHA256) {
		_ = tmp.Close()
		return errs.Newf(errs.PrecheckFailed, "source system.img hash mismatch: expected %s, got %s; refusing plaintext mode", dataEncryptionOriginalSHA256, got)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := root.ReplaceWithRetry(tmpName, dst); err != nil {
		return errs.Wrap(errs.Internal, err, "cannot atomically replace patched system.img")
	}
	return nil
}
