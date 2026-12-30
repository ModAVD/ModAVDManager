package ksu

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"modavd/internal/guestpatch"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
)

const (
	digitalisSuffix  = "_digitalis"
	digitalisVersion = "1"
	digitalisLibrary = "system/lib64/libberberis_arm64.so"
	digitalisRunner  = "system/bin/berberis_program_runner_binfmt_misc_arm64"
)

// The Linux SDK is installed separately. When no package entry exists, the
// SHA256SUMS from ModAVD/ModAVDDigitalis v1.2.5 is an independent trust anchor.
// A broken or mismatching package entry never falls through to this digest.
const linuxDigitalis125 = "b083b46670c7671253fb2b1b54881977a534f69ab054910e2eb5e8171e91c8bf"

func digitalisProperties(version string) string {
	return "id=" + NextModuleID + digitalisSuffix + "\nname=ModAVD Digitalis ARM64\n" +
		"version=" + version + "\nversionCode=" + digitalisVersion + "\n" +
		"author=ModAVD\ndescription=Optional ARM64 native bridge for Android 17 Google Play x86_64\n"
}

func readDigitalisFile(root *os.Root, name string, limit int64) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return nil, fmt.Errorf("invalid Digitalis file: %s", name)
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return nil, fmt.Errorf("invalid Digitalis file: %s", name)
	}
	return data, nil
}

type digitalisBundle struct {
	Digest, Version string
	files           []ModuleFile
	library, runner string
}

var digitalisLine = regexp.MustCompile(`^[0-9a-f]{64}  system/[A-Za-z0-9_@.+/-]+\n$`)

// Check the entire list before opening payload files. Both hosts must agree
// on names even when the underlying filesystem folds case.
func validDigitalisManifest(manifest string) bool {
	files := make(map[string]bool)
	dirs := make(map[string]bool)
	for line := range strings.Lines(manifest) {
		if !digitalisLine.MatchString(line) {
			return false
		}
		_, path, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "  ")
		name := strings.ToLower(path)
		if !filepath.IsLocal(name) || files[name] || dirs[name] {
			return false
		}
		for _, part := range strings.Split(name, "/") {
			if part == "" || part == "." || part == ".." {
				return false
			}
		}
		for i := range name {
			if name[i] == '/' {
				if files[name[:i]] {
					return false
				}
				dirs[name[:i]] = true
			}
		}
		files[name] = true
	}
	return len(files) > 0
}

func (s Service) warnCustomDigitalis(index int, bundle *digitalisBundle) {
	if bundle != nil && bundle.Version == "custom" {
		s.Log.Warnf("实例 %d 用的不是随包的 Digitalis", index)
	}
}

func digitalisRelease(r *root.Root, dir, digest string, allowStandalone bool) string {
	// Bind trust to the exact location selected for this boot. Never use
	// the standalone digest to bypass a missing or broken bundle entry.
	bundled := dir == filepath.Join(r.Dir, root.LinuxGuestDir, "digitalis")
	sumsPath := "sdk/emulator/engine-next/digitalis/SHA256SUMS"
	if bundled {
		sumsPath = root.LinuxGuestDir + "/digitalis/SHA256SUMS"
	}
	c, err := r.PackagedComponent("digitalis")
	if err == nil && c.Files[sumsPath].SHA256 == digest {
		return c.Version
	}
	if allowStandalone && !bundled && digest == linuxDigitalis125 &&
		(errors.Is(err, os.ErrNotExist) || errors.Is(err, root.ErrComponentAbsent)) {
		return "1.2.5"
	}
	return "custom"
}

func loadDigitalis(r *root.Root, dir string, allowStandalone bool) (digitalisBundle, error) {
	var bundle digitalisBundle
	files, err := os.OpenRoot(dir)
	if err != nil {
		return bundle, err
	}
	defer files.Close()
	manifest, err := readDigitalisFile(files, "SHA256SUMS", 16<<10)
	if err != nil {
		return bundle, err
	}
	list := string(manifest)
	if !validDigitalisManifest(list) {
		return bundle, fmt.Errorf("invalid Digitalis manifest")
	}
	bundle.Digest = guestpatch.SHA256Hex(manifest)
	bundle.Version = digitalisRelease(r, dir, bundle.Digest, allowStandalone)
	bundle.files = append(bundle.files, ModuleFile{"payload/SHA256SUMS", manifest})
	remaining := int64(32 << 20)
	for line := range strings.Lines(list) {
		hash, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "  ")
		data, err := readDigitalisFile(files, name, remaining)
		if err != nil {
			return bundle, err
		}
		if guestpatch.SHA256Hex(data) != hash {
			return bundle, fmt.Errorf("Digitalis SHA-256 mismatch: %s", name)
		}
		remaining -= int64(len(data))
		bundle.files = append(bundle.files, ModuleFile{"payload/" + name, data})
		switch name {
		case digitalisLibrary:
			bundle.library = hash
		case digitalisRunner:
			bundle.runner = hash
		}
	}
	if bundle.library == "" || bundle.runner == "" {
		return bundle, fmt.Errorf("incomplete Digitalis manifest")
	}
	return bundle, nil
}

// CheckDigitalis keeps the verified bytes for this Linux boot. Explicit
// selection still allows a locally built component after per-file checks.
func (m *StockModules) CheckDigitalis(r *root.Root) (string, error) {
	m.bundle = nil
	dir := PlayDigitalisDir(r.NextGuestDir())
	if !m.autoDigitalis {
		// An explicit choice keeps a manually installed build usable.
		local := PlayDigitalisDir(r.EngineEmulatorDir())
		if _, err := os.Lstat(local); !errors.Is(err, os.ErrNotExist) {
			dir = local
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("the Digitalis component is not a directory")
	}
	bundle, err := loadDigitalis(r, dir, true)
	if err != nil {
		return "", err
	}
	if m.autoDigitalis && bundle.Version == "custom" {
		return "", errors.New("Digitalis 未匹配整包清单或受信任的 Linux 版本")
	}
	m.bundle = &bundle
	return bundle.Digest, nil
}

func (bundle digitalisBundle) archive() ([]byte, error) {
	return zipNextFiles(append(bundle.files,
		ModuleFile{"module.prop", []byte(digitalisProperties(bundle.Version))},
		ModuleFile{"post-fs-data.sh", []byte(digitalisPostFS(bundle.Digest))},
		ModuleFile{"boot-completed.sh", []byte(digitalisCompleted)},
	))
}

func (bundle *digitalisBundle) ensureDigitalis(guest GuestIO, profile kernelsu.Profile, dir string, trace Trace) (bool, error) {
	if bundle == nil {
		return false, fmt.Errorf("missing Digitalis launch bundle")
	}
	restart, err := ensureStockModule(guest, profile, dir, trace, stockModuleSpec{
		suffix: digitalisSuffix, version: digitalisVersion, digest: bundle.Digest, archive: bundle.archive,
	})
	if err != nil || restart {
		return restart, err
	}
	return false, bundle.verify(guest)
}
