//go:build !windows && (!darwin || !arm64 || !cgo) && (!linux || !amd64)

// Copyright 2026 Ji Mao Cai
package diag

import (
	"io/fs"
	"os"

	"modavd/internal/logx"
)

func unlinkRetained(LogFile, *logx.Logger) UnlinkResult { return UnlinkFailed }

func snapshotLog(path string) (fs.FileInfo, error) { return os.Lstat(path) }

func holdDiagnosticDirectory(string, fs.FileInfo) (*os.File, error) { return nil, os.ErrPermission }
