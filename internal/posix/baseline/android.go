//go:build darwin || linux

package baseline

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"modavd/internal/posix"
)

// A Donor owns a disposable first boot. It must report success only after
// dexopt, a bounded export and a verified shutdown of that exact process.
type Donor func(context.Context, Key, string, io.Writer) error

// These are optional host executables inside the immutable, signed Core.
// Never search PATH or the workspace for a formatter or a verifier.
const (
	Formatter   = "libexec/modavd/mke2fs"
	Checker     = "libexec/modavd/e2fsck"
	maxExport   = 256 << 20
	maxArtifact = 96 << 20
)

type androidGuest struct {
	format, check string
	key           [32]byte
	donor         Donor
}

// Android binds an authenticated workspace to a previously verified Core.
// Canonicalize only the parent (e.g. /var on macOS). The Core directory
// and the two tools beneath it may not themselves be aliases.
func Android(core string, secret [32]byte, run Donor) (Guest, error) {
	if !filepath.IsAbs(core) || secret == [32]byte{} || run == nil {
		return nil, syscall.EINVAL
	}
	core = filepath.Clean(core)
	parent, err := filepath.EvalSymlinks(filepath.Dir(core))
	if err != nil {
		return nil, err
	}
	core = filepath.Join(parent, filepath.Base(core))
	st, err := os.Lstat(core)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, ErrIsolation
	}
	g := &androidGuest{format: filepath.Join(core, Formatter), check: filepath.Join(core, Checker), key: secret, donor: run}
	for _, path := range []string{g.format, g.check} {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, ErrIsolation
		}
		if info.Mode().Perm()&0111 == 0 {
			return nil, &os.PathError{Op: "execute", Path: path, Err: os.ErrPermission}
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, err
		}
		if real != path {
			return nil, ErrIsolation
		}
	}
	return g, nil
}

func androidKey(k Key) bool {
	return k.valid() && k.API == 35 && k.ABI == "arm64-v8a" && k.Init == 1
}

func (g *androidGuest) authenticate(k Key, sum string) string {
	mac := hmac.New(sha256.New, g.key[:])
	mac.Write([]byte("modavd-android-art-v1\x00" + k.ID() + sum))
	return hex.EncodeToString(mac.Sum(nil))
}

type limitedExport struct {
	w    io.Writer
	left int64
}

func (l *limitedExport) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		return 0, ErrIsolation
	}
	n, err := l.w.Write(p)
	l.left -= int64(n)
	return n, err
}

// Never copy the donor disk, accounts, Android IDs, ADB authorizations,
// snapshots, keys or free blocks. Project only newly compiled system APK
// artifacts into an empty filesystem with host-chosen paths and metadata.
func (g *androidGuest) Build(ctx context.Context, k Key, path string) (string, error) {
	if !androidKey(k) {
		return "", ErrTemplate
	}
	stage, err := os.MkdirTemp(filepath.Dir(path), ".sysprep-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	input, err := os.OpenFile(filepath.Join(stage, "donor.tar"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer input.Close()
	donor := filepath.Join(stage, "donor")
	if err = os.Mkdir(donor, 0700); err != nil {
		return "", err
	}
	if err = g.donor(ctx, k, donor, &limitedExport{input, maxExport}); err != nil {
		return "", err
	}
	// Remove the donor AVD and its disposable keys before formatting.
	if err = os.RemoveAll(donor); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if _, err = input.Seek(0, 0); err != nil {
		return "", err
	}
	clean, err := os.OpenFile(filepath.Join(stage, "clean.tar"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	err = errors.Join(projectART(ctx, input, clean), clean.Close())
	if err != nil {
		return "", err
	}

	// Start with a new sparse file. No journal or unallocated data comes
	// from the donor. mke2fs consumes a canonical tar, not a guest directory.
	disk, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer disk.Close()
	size := int64(k.DataGB) << 30
	if err = disk.Truncate(size); err != nil {
		return "", err
	}
	if err = runTool(ctx, stage, g.format, 3*time.Minute, "-q", "-F", "-t", "ext4", "-b", "4096", "-I", "256", "-i", "16384", "-m", "0", "-U", "clear",
		"-O", "extents,filetype,sparse_super,extra_isize,ext_attr,dir_index,encrypt,large_file,uninit_bg,has_journal",
		"-E", "lazy_itable_init=1,lazy_journal_init=1,root_owner=0:0", "-d", clean.Name(), path); err != nil {
		return "", err
	}
	if err = runTool(ctx, stage, g.check, 3*time.Minute, "-f", "-n", path); err != nil {
		return "", err
	}
	st, err := disk.Stat()
	if err != nil {
		return "", err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !os.SameFile(st, current) || !posix.OwnedFile(st) || st.Size() != size {
		return "", ErrIsolation
	}
	sum, err := fingerprint(ctx, disk, size)
	if err != nil {
		return "", err
	}
	return g.authenticate(k, sum), ctx.Err()
}

// Truncate diagnostics, never the pipe. A verbose formatter must be able
// to finish even when we already have enough text to report its exit.
type toolLog []byte

func (b *toolLog) Write(p []byte) (int, error) {
	const limit = 16 << 10
	n := len(p)
	fill := min(n, limit-len(*b))
	*b = append(*b, p[:fill]...)
	if p = p[fill:]; len(p) != 0 {
		// Keep the first diagnostic and the final error. Separate them
		// so truncation cannot splice unrelated words into an errno.
		tail := (*b)[limit/2:]
		if len(p) >= len(tail) {
			copy(tail, p[len(p)-len(tail):])
		} else {
			copy(tail, tail[len(p):])
			copy(tail[len(tail)-len(p):], p)
		}
		tail[0] = '\n'
	}
	return n, nil
}

func runTool(ctx context.Context, dir, path string, limit time.Duration, args ...string) error {
	run, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := posix.BoundCommand(run, path, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + dir, "TMPDIR=" + dir, "MKE2FS_CONFIG=/dev/null", "E2FSCK_CONFIG=/dev/null"}
	var diagnostics toolLog
	cmd.Stderr = &diagnostics
	err := cmd.Run()
	if run.Err() != nil {
		return run.Err()
	}
	if err == nil {
		return nil
	}
	var status *exec.ExitError
	if !errors.As(err, &status) {
		return err
	}
	message := strings.ToLower(string(diagnostics))
	for _, code := range []syscall.Errno{syscall.ENOSPC, syscall.EIO, syscall.EACCES, syscall.EPERM, syscall.EROFS, syscall.EDQUOT} {
		if strings.Contains(message, code.Error()) {
			return code
		}
	}
	return ErrTemplate
}

// The cache computes digest from the open, stopped disk, including all
// allocated nonzero blocks. A mutable workspace receipt alone is insufficient.
// Check ext4 independently before accepting the workspace-specific proof.
func (g *androidGuest) Audit(ctx context.Context, k Key, image Image) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	size := image.Size
	if !androidKey(k) || size != int64(k.DataGB)<<30 ||
		!sha.MatchString(image.Digest) || !hmac.Equal([]byte(g.authenticate(k, image.Digest)), []byte(image.Proof)) {
		return ErrIsolation
	}
	var sb [1024]byte
	if _, err := image.ReadAt(sb[:], 1024); err != nil {
		return err
	}
	le := binary.LittleEndian
	if le.Uint16(sb[56:]) != 0xef53 || le.Uint16(sb[58:]) != 1 || le.Uint32(sb[24:]) != 2 ||
		int64(le.Uint32(sb[4:]))*4096 != size || le.Uint32(sb[336:]) != 0 ||
		le.Uint32(sb[96:])&4 != 0 || !bytes.Equal(sb[104:120], make([]byte, 16)) {
		return ErrIsolation
	}
	// This verifies the sealed bytes and header. Boot and shutdown are the
	// trusted donor's responsibility. No Android identities are inferred.
	return nil
}

// API 35, arm64, system image only. No app data, profiles, home paths,
// symbolic links, alternate ABIs or files supplied by the user are eligible.
var systemArtifact = regexp.MustCompile("^(system|system_ext|product)@(priv-app|app)@([A-Za-z0-9_.-]+)@([A-Za-z0-9_.-]+)[.]apk@classes[.](dex|vdex)$")

// Ignore harmless timestamps and descriptive metadata. Paths and sizes
// are validated on the decoded header, and xattrs are never imported.
func safePAX(h *tar.Header) bool {
	for key := range h.PAXRecords {
		switch key {
		case "atime", "ctime", "mtime", "comment", "path", "size", "uid", "gid", "uname", "gname":
		default:
			return false
		}
	}
	return len(h.Xattrs) == 0
}

func projectART(ctx context.Context, src io.Reader, dst io.Writer) error {
	archive := tar.NewReader(src)
	out := tar.NewWriter(dst)
	for _, dir := range []string{"dalvik-cache", "dalvik-cache/arm64"} {
		if err := out.WriteHeader(&tar.Header{Name: dir + "/", Typeflag: tar.TypeDir, Mode: 0771, Format: tar.FormatUSTAR}); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.Join(ErrIsolation, err)
		}
		name := h.Name
		match := systemArtifact.FindStringSubmatch(name)
		if len(match) == 0 || len(name) > 180 || !strings.HasPrefix(match[3], "Settings") || match[3] != match[4] || strings.HasPrefix(match[3], ".") ||
			h.Typeflag != tar.TypeReg || h.Linkname != "" || !safePAX(h) || seen[name] || len(seen) >= 32 ||
			h.Size < 64 || h.Size > maxArtifact || h.Size > maxExport-total {
			return ErrIsolation
		}
		seen[name] = true
		total += h.Size
		var head [64]byte
		if _, err = io.ReadFull(archive, head[:]); err != nil {
			return errors.Join(ErrIsolation, err)
		}
		if match[5] == "vdex" {
			if string(head[:4]) != "vdex" {
				return ErrIsolation
			}
		} else if string(head[:6]) != "\x7fELF\x02\x01" || binary.LittleEndian.Uint16(head[16:]) != 3 || binary.LittleEndian.Uint16(head[18:]) != 183 {
			return ErrIsolation
		}
		clean := tar.Header{Name: "dalvik-cache/arm64/" + name, Typeflag: tar.TypeReg, Mode: 0644, Size: h.Size, Uid: 1000, Gid: 1000, Format: tar.FormatPAX}
		if err = out.WriteHeader(&clean); err != nil {
			return err
		}
		if _, err = out.Write(head[:]); err != nil {
			return err
		}
		if _, err = io.Copy(out, archive); err != nil {
			return errors.Join(ErrIsolation, err)
		}
	}
	if len(seen) == 0 {
		return ErrIsolation
	}
	for name := range seen {
		prefix, _, _ := strings.Cut(name, ".apk@classes.")
		if !seen[prefix+".apk@classes.dex"] || !seen[prefix+".apk@classes.vdex"] {
			return ErrIsolation
		}
	}
	return out.Close()
}
