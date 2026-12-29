//go:build (darwin && arm64 && cgo) || (linux && amd64)

package diag

import (
	"errors"
	"io/fs"
	"os"

	"modavd/internal/host"
	"modavd/internal/logx"
)

func snapshotLog(path string) (fs.FileInfo, error) { return os.Lstat(path) }

func unlinkRetained(candidate LogFile, log *logx.Logger) UnlinkResult {
	if err := host.UnlinkRetained(candidate.Path, candidate.Info, candidate.Dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return UnlinkGone
		}
		log.Debugf("旧日志 %s 不能安全删除: %v", candidate.Name, err)
		return UnlinkFailed
	}
	return UnlinkRemoved
}

func holdDiagnosticDirectory(string, fs.FileInfo) (*os.File, error) { return nil, os.ErrPermission }

func platformFileInUse(path string) (bool, bool) { return host.FileInUse(path) }

func inUseCheck() func(string) (bool, bool) { return host.InUseCheck() }
