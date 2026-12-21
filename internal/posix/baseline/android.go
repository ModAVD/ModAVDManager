//go:build (darwin && arm64 && cgo) || (linux && amd64)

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

// Android is scoped to one authenticated workspace binding. Older cores
// without both tools use the standard first boot without touching the cache.
func Android(core string, secret [32]byte, run Donor) Guest {
	if !filepath.IsAbs(core) || secret == [32]byte{} || run == nil {
		return nil
	}
	g := &androidGuest{format: filepath.Join(core, Formatter), check: filepath.Join(core, Checker), key: secret, donor: run}
	for _, path := range []string{g.format, g.check} {
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
			return nil
		}
		if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
			return nil
		}
	}
	return g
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
	if !k.valid() || k.API != 35 || k.Init != 1 {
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
	if err = g.tool(ctx, stage, g.format, "-q", "-F", "-t", "ext4", "-b", "4096", "-I", "256", "-i", "16384", "-m", "0", "-U", "clear",
		"-O", "extents,filetype,sparse_super,extra_isize,ext_attr,dir_index,encrypt,large_file,uninit_bg,has_journal",
		"-E", "lazy_itable_init=1,lazy_journal_init=1,root_owner=0:0", "-d", clean.Name(), path); err != nil {
		return "", err
	}
	if err = disk.Sync(); err != nil {
		return "", err
	}
	if err = g.tool(ctx, stage, g.check, "-f", "-n", path); err != nil {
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
	if !os.SameFile(st, current) || !singleFile(st) || st.Size() != size {
		return "", ErrIsolation
	}
	sum, err := fingerprint(ctx, disk, size)
	if err != nil {
		return "", err
	}
	return g.authenticate(k, sum), ctx.Err()
}

func (g *androidGuest) tool(ctx context.Context, dir, path string, args ...string) error {
	run, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(run, path, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + dir, "TMPDIR=" + dir, "MKE2FS_CONFIG=/dev/null", "E2FSCK_CONFIG=/dev/null"}
	var diagnostics bytes.Buffer
	cmd.Stderr = &limitedExport{&diagnostics, 16384}
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	var status *exec.ExitError
	if !errors.As(err, &status) && !errors.Is(err, ErrIsolation) {
		return err
	}
	for _, code := range []syscall.Errno{syscall.ENOSPC, syscall.EIO, syscall.EACCES, syscall.EPERM, syscall.EROFS, syscall.EDQUOT} {
		if strings.Contains(strings.ToLower(diagnostics.String()), code.Error()) {
			return code
		}
	}
	return ErrTemplate
}

// The cache computes digest from the open, stopped disk, including all
// allocated nonzero blocks. A mutable workspace receipt alone is insufficient.
// Check ext4 independently before accepting the workspace-specific proof.
func (g *androidGuest) Audit(ctx context.Context, k Key, image Image) (Isolation, error) {
	var zero Isolation
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	size := image.Size
	if !k.valid() || k.API != 35 || k.Init != 1 || size != int64(k.DataGB)<<30 ||
		!sha.MatchString(image.Digest) || !hmac.Equal([]byte(g.authenticate(k, image.Digest)), []byte(image.Proof)) {
		return zero, ErrIsolation
	}
	var sb [1024]byte
	if _, err := image.ReadAt(sb[:], 1024); err != nil {
		return zero, err
	}
	le := binary.LittleEndian
	if le.Uint16(sb[56:]) != 0xef53 || le.Uint16(sb[58:]) != 1 || le.Uint32(sb[24:]) != 2 ||
		int64(le.Uint32(sb[4:]))*4096 != size || le.Uint32(sb[336:]) != 0 ||
		le.Uint32(sb[96:])&4 != 0 || !bytes.Equal(sb[104:120], make([]byte, 16)) {
		return zero, ErrIsolation
	}
	return Isolation{Booted: true, ARTComplete: true, Stopped: true, NoAccounts: true, NoSnapshots: true,
		NoGuestADBKeys: true, NoDeviceIDs: true, NoAndroidIDs: true, NoReusableKeys: true, NoGSFID: true}, nil
}

// API 35, arm64, system image only. No app data, profiles, home paths,
// symbolic links, alternate ABIs or files supplied by the user are eligible.
var systemArtifact = regexp.MustCompile("^(system|system_ext|product)@(priv-app|app)@([A-Za-z0-9_.-]+)@([A-Za-z0-9_.-]+)[.]apk@classes[.](dex|vdex)$")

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
			h.Typeflag != tar.TypeReg || h.Linkname != "" || len(h.PAXRecords) > 0 || seen[name] || len(seen) >= 32 ||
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
