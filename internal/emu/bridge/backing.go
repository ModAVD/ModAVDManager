// Package bridgebacking enrolls, verifies and repairs executable-bridge overlay backing files.
package bridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"modavd/internal/errs"
	"modavd/internal/host"
	"os"
	"path/filepath"
)

const BackingFile = "modavd-bridge-backings.json"

// Proof is one record per system/vendor overlay, kept with the instance. Previous is the
// header path before the last repair: either header can survive an interrupted move.
type Proof struct {
	Path     string `json:"path"`
	Previous string `json:"previous,omitempty"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Stamp    string `json:"stamp,omitempty"`
}

type Disk struct {
	Overlay, Old, Target string
	VirtualSize          int64 // zero before the emulator creates the overlay
	Stale                bool
}

func (p Proof) MatchesSource(path string) bool {
	return IsDigest(p.SHA256) && p.Size > 0 && (path == p.Path || path == p.Previous)
}

func (d Disk) Verify(ctx context.Context, base *os.File, proof Proof) (Proof, error) {
	fi, err := base.Stat()
	if err != nil {
		return proof, err
	}
	if !fi.Mode().IsRegular() || fi.Size() <= 0 || (d.VirtualSize != 0 && fi.Size() != d.VirtualSize) {
		return proof, backingError(d.Overlay, d.Old, d.Target, "候选镜像类型或大小不符")
	}
	stamp := host.FileChangeStamp(base)
	// The stamp only saves a full read on an ordinary boot. Every rebase hashes
	// the candidate, including a same-volume rename that preserves the file ID.
	if !d.Stale && stamp != "" && proof.Stamp == stamp && proof.Path == base.Name() && proof.Size == fi.Size() && IsDigest(proof.SHA256) {
		return proof, nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, cancelReader{ctx, base}); err != nil {
		return proof, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if d.VirtualSize != 0 && proof.SHA256 != "" && (proof.Size != fi.Size() || proof.SHA256 != sum) {
		return proof, backingError(d.Overlay, d.Old, d.Target, "候选镜像与实例记录的大小或 SHA-256 不符")
	}
	next := Proof{Path: base.Name(), Size: fi.Size(), SHA256: sum, Stamp: stamp}
	if d.Stale {
		next.Previous = d.Old
	}
	return next, nil
}

func backingError(overlay, old, target, why string) error {
	return errs.Newf(errs.PrecheckFailed, "无法接回 %s 的后备镜像（原路径 %s，当前 SDK %s）：%s", overlay, old, target, why).
		WithAdvice("保留实例和覆盖层。将根目录和原镜像恢复到搬迁前的位置，用新版管理器开机、关机一次再整体搬迁；已有校验记录时可直接将原镜像恢复到当前 SDK")
}

func WriteProofs(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".bridge-proof-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return host.MoveFileReplaceThrough(tmp.Name(), path)
}
