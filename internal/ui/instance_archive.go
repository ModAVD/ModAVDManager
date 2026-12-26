// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"context"
	"net/http"
	"path/filepath"

	"modavd/internal/errs"
)

type instanceArchivePath struct {
	Path string `json:"path"`
}

func (s *server) handleInstanceExport(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var body instanceArchivePath
	if !decode(w, r, &body) || !checkInstanceArchivePath(w, body.Path) {
		return
	}
	s.respondJob(w)(s.startJob(kindInstanceExport, i, func(ctx context.Context, j *job, b backend) (any, error) {
		return b.ExportInstance(ctx, i, body.Path, s.progressFn(j))
	}))
}

func (s *server) handleInstanceImport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		instanceArchivePath
		Title string `json:"title"`
	}
	if !decode(w, r, &body) || !checkInstanceArchivePath(w, body.Path) {
		return
	}
	s.respondJob(w)(s.startRootJob(kindInstanceImport, func(ctx context.Context, j *job, b backend) (any, error) {
		res, err := b.ImportInstance(ctx, body.Path, body.Title, s.progressFn(j))
		if err == nil {
			s.hub.dropCached()
			s.hub.requestRefresh()
		}
		return res, err
	}))
}

// The page sends a local path, never the contents of the possibly very large archive.
func checkInstanceArchivePath(w http.ResponseWriter, path string) bool {
	if !filepath.IsAbs(path) {
		writeError(w, errs.New(errs.Usage, "请选择本机 .modavd 文件的完整路径"))
		return false
	}
	return true
}
