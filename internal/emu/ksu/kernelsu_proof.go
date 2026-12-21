package ksu

import (
	"encoding/json"
	"errors"
	"fmt"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"

	"modavd/internal/avd"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
)

type kernelSUProof struct {
	KernelRelease string `json:"kernel_release"`
	KernelSHA256  string `json:"kernel_sha256"`
	StockSHA256   string `json:"stock_ramdisk_sha256"`
	ModuleSHA256  string `json:"module_sha256"`
	InitSHA256    string `json:"ksuinit_sha256"`
	RamdiskSHA256 string `json:"patched_ramdisk_sha256"`
}

func (s Service) makeKernelSUProof(in *avd.Instance, ramdisk string) (kernelSUProof, error) {
	return kernelSUProofFor(s.KernelSUImageDir(in), s.KernelSUDir(), ramdisk)
}

func kernelSUProofFor(image, sdk, ramdisk string) (kernelSUProof, error) {
	kernel := filepath.Join(image, "kernel-ranchu")
	release, _, err := kernelsu.ReadKernelRelease(kernel)
	if err != nil {
		return kernelSUProof{}, err
	}
	proof := kernelSUProof{
		KernelRelease: release,
		KernelSHA256:  fileSHA256(kernel),
		StockSHA256:   fileSHA256(filepath.Join(image, "ramdisk.img")),
		ModuleSHA256:  fileSHA256(filepath.Join(sdk, "kernelsu.ko")),
		InitSHA256:    fileSHA256(filepath.Join(sdk, "ksuinit")),
		RamdiskSHA256: fileSHA256(ramdisk),
	}
	if proof.KernelSHA256 == "" || proof.StockSHA256 == "" || proof.ModuleSHA256 == "" ||
		proof.InitSHA256 == "" || proof.RamdiskSHA256 == "" {
		return kernelSUProof{}, errors.New("KernelSU ramdisk or a build input cannot be read")
	}
	return proof, nil
}

func (s Service) checkKernelSUProof(in *avd.Instance, ramdisk string) error {
	data, err := os.ReadFile(ramdisk + ".json")
	if err != nil {
		return err
	}
	var saved kernelSUProof
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	current, err := s.makeKernelSUProof(in, ramdisk)
	if err != nil {
		return err
	}
	if saved != current {
		return errors.New("KernelSU ramdisk inputs have changed")
	}
	return nil
}

func (s Service) commitKernelSURamdisk(i int, candidate, path string, proof kernelSUProof) error {
	paths := []string{path, path + ".json"}
	backups := make(map[string]string, len(paths))
	keepBackups := false
	defer func() {
		if !keepBackups {
			for _, backup := range backups {
				_ = os.Remove(backup)
			}
		}
	}()
	for _, file := range paths {
		if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		t, err := os.CreateTemp(filepath.Dir(file), ".modavd-kernelsu-backup-*")
		if err != nil {
			return err
		}
		backups[file] = t.Name()
		if err := t.Close(); err != nil {
			return err
		}
		if err := copyFileBytes(file, t.Name()); err != nil {
			return fmt.Errorf("back up %s: %w", file, err)
		}
	}
	data, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	if err := root.ReplaceWithRetry(candidate, path); err != nil {
		return err
	}
	if err = contract.WriteFileReplace(paths[1], data, "kernelsu"); err == nil {
		err = s.setKernelSUWanted(i, true)
	}
	if err == nil {
		return nil
	}
	var rollback error
	for _, file := range paths {
		if backup := backups[file]; backup != "" {
			if e := root.ReplaceWithRetry(backup, file); e != nil {
				rollback = errors.Join(rollback, fmt.Errorf("restore %s from %s: %w", file, backup, e))
			}
		} else if e := os.Remove(file); e != nil && !errors.Is(e, os.ErrNotExist) {
			rollback = errors.Join(rollback, e)
		}
	}
	if rollback != nil {
		keepBackups = true
		return RecoveryError(err, rollback)
	}
	return err
}
