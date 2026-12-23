package ksu

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/kernelsu"
)

const (
	DigitalisDigest     = "39caef3285e822be6681b736c2ad24470e4b8516ba85f14e48a82364254f344c"
	digitalisSuffix     = "_digitalis"
	digitalisVersion    = "1"
	digitalisLibrary    = "system/lib64/libberberis_arm64.so"
	digitalisRunner     = "system/bin/berberis_program_runner_binfmt_misc_arm64"
	digitalisProperties = "id=" + NextModuleID + digitalisSuffix + "\nname=ModAVD Digitalis ARM64\n" +
		"version=android17-2938070\nversionCode=" + digitalisVersion + "\n" +
		"author=ModAVD\ndescription=Optional ARM64 native bridge for Android 17 Google Play x86_64\n"
)

func readDigitalisFile(root *os.Root, name, digest string, limit int64) ([]byte, error) {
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
	if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return nil, fmt.Errorf("Digitalis SHA-256 mismatch: %s", name)
	}
	return data, nil
}

type digitalisBundle struct {
	files           []ModuleFile
	library, runner string
}

func loadDigitalis(dir, digest string) (digitalisBundle, error) {
	var bundle digitalisBundle
	root, err := os.OpenRoot(dir)
	if err != nil {
		return bundle, err
	}
	defer root.Close()
	manifest, err := readDigitalisFile(root, "SHA256SUMS", digest, 16<<10)
	if err != nil {
		return bundle, err
	}
	bundle.files = append(bundle.files, ModuleFile{"payload/SHA256SUMS", manifest})
	remaining := int64(32 << 20)
	for line := range strings.Lines(string(manifest)) {
		hash, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "  ")
		if !ok || !strings.HasPrefix(name, "system/") || !filepath.IsLocal(name) {
			return bundle, fmt.Errorf("invalid Digitalis manifest")
		}
		data, err := readDigitalisFile(root, name, hash, remaining)
		if err != nil {
			return bundle, err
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

func CheckDigitalis(engineDir string) error {
	_, err := loadDigitalis(filepath.Join(engineDir, "digitalis"), DigitalisDigest)
	return err
}

func (bundle digitalisBundle) archive() ([]byte, error) {
	return zipNextFiles(append(bundle.files,
		ModuleFile{"module.prop", []byte(digitalisProperties)},
		ModuleFile{"post-fs-data.sh", []byte(digitalisPostFS)},
		ModuleFile{"boot-completed.sh", []byte(digitalisCompleted)},
	))
}

func EnsureDigitalis(guest GuestIO, profile kernelsu.Profile, dir string, trace Trace, engineDir string) (bool, error) {
	bundle, err := loadDigitalis(filepath.Join(engineDir, "digitalis"), DigitalisDigest)
	if err != nil {
		return false, err
	}
	restart, err := ensureStockModule(guest, profile, dir, trace, stockModuleProbe(digitalisSuffix), digitalisVersion, bundle.archive)
	if err != nil || restart {
		return restart, err
	}
	return false, bundle.verify(guest)
}
