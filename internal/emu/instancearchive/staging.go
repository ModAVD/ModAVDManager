package instancearchive

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"modavd/internal/emu/disk"
	"modavd/internal/errs"
)

const stageMarker = ".modavd-import-owner-v1"

func stageFor(dst string) string {
	return filepath.Join(filepath.Dir(dst), ".modavd-import-"+filepath.Base(dst))
}

// StageOccupied reports whether the staging name already exists, not whether we own it.
func StageOccupied(dst string) bool {
	_, err := os.Lstat(stageFor(dst))
	return err == nil
}

// InterruptedStage identifies only a stage marked by Install for this exact slot.
// Old unmarked/random directories have no recoverable owner and are never adopted.
func InterruptedStage(dst string) string {
	stage := stageFor(dst)
	if !disk.TrustedNextGrowthDir(stage, stage) {
		return ""
	}
	marker := filepath.Join(stage, stageMarker)
	st, err := os.Lstat(marker)
	if err != nil || !st.Mode().IsRegular() || disk.CheckCompactOverlayLinks(marker, st) != nil {
		return ""
	}
	f, err := regular(marker)
	if err != nil {
		return ""
	}
	defer f.Close()
	owner := filepath.Base(dst)
	b, err := io.ReadAll(io.LimitReader(f, int64(len(owner)+1)))
	if err != nil || string(b) != owner {
		return ""
	}
	return stage
}

// ClearInterrupted runs under the target's create lock. Never remove an unknown
// entry or follow a link. Checking the whole flat stage first preserves ambiguous
// directories intact. The owner's marker is removed last so a failure is retryable.
func ClearInterrupted(dst string) error {
	stage := InterruptedStage(dst)
	if stage == "" {
		return nil
	}
	r, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer r.Close()
	entries, err := fs.ReadDir(r.FS(), ".")
	if err != nil {
		return err
	}
	var files []string
	for _, d := range entries {
		n := d.Name()
		switch n {
		case stageMarker:
			continue
		case "userdata.img", "userdata.img.qcow2", "encryptionkey.img.qcow2", "merge.raw":
			info, e := r.Lstat(n)
			if e != nil {
				return e
			}
			if info.Mode().IsRegular() && disk.CheckCompactOverlayLinks(filepath.Join(stage, n), info) == nil {
				files = append(files, n)
				continue
			}
		}
		return errs.New(errs.Internal, "上次导入留下的文件中有无法识别的文件，已停止清理").WithOutput(n)
	}
	for _, n := range files {
		if err := r.Remove(n); err != nil {
			return err
		}
	}
	owned, err := r.Stat(".")
	if err != nil {
		return err
	}
	cur, err := os.Lstat(stage)
	if err != nil || !os.SameFile(owned, cur) {
		return errs.New(errs.Internal, "清理期间导入临时目录发生变化，已停止清理").WithOutput(stage)
	}
	if err := r.Remove(stageMarker); err != nil {
		return err
	}
	if err := r.Close(); err != nil {
		return err
	}
	return os.Remove(stage)
}
