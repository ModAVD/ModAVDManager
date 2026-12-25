package ksu

import (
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

func loadDigitalis(r *root.Root, dir string) (digitalisBundle, error) {
	var bundle digitalisBundle
	root, err := os.OpenRoot(dir)
	if err != nil {
		return bundle, err
	}
	defer root.Close()
	manifest, err := readDigitalisFile(root, "SHA256SUMS", 16<<10)
	if err != nil {
		return bundle, err
	}
	list := string(manifest)
	if !validDigitalisManifest(list) {
		return bundle, fmt.Errorf("invalid Digitalis manifest")
	}
	// The updater verifies package files. Use the package manifest instead of
	// a compiled-in hash for automatic selection. Only explicit opt-in permits custom builds.
	bundle.Digest = guestpatch.SHA256Hex(manifest)
	bundle.Version = "custom"
	const sumsPath = "sdk/emulator/engine-next/digitalis/SHA256SUMS"
	if c, err := r.PackagedComponent("digitalis"); err == nil && c.Files[sumsPath].SHA256 == bundle.Digest {
		bundle.Version = c.Version
	}
	bundle.files = append(bundle.files, ModuleFile{"payload/SHA256SUMS", manifest})
	remaining := int64(32 << 20)
	for line := range strings.Lines(list) {
		hash, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "  ")
		data, err := readDigitalisFile(root, name, remaining)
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

// CheckDigitalis keeps the verified bytes for this Linux boot.
func (m *StockModules) CheckDigitalis(r *root.Root) (string, error) {
	bundle, err := loadDigitalis(r, PlayDigitalisDir(r.EngineEmulatorDir()))
	if err != nil {
		return "", err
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
	restart, err := ensureStockModule(guest, profile, dir, trace, stockModuleProbe(digitalisSuffix), digitalisVersion, bundle.Digest, bundle.archive)
	if err != nil || restart {
		return restart, err
	}
	return false, bundle.verify(guest)
}
