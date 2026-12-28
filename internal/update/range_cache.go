package update

// The ZIP directory and its root manifest are always fetched from the
// official source on each attempt. The published archive digest identifies
// the cached compressed range; it is not a substitute for the existing CRC
// and final per-file manifest verification.

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modavd/internal/errs"
)

func resumableRangeGroup(g rangeGroup) bool {
	if g.length <= rangeMaxGroup {
		return false
	}
	for _, e := range g.members {
		if strings.EqualFold(e.rel, manifestName) {
			return false
		}
	}
	return true
}

func rangeCacheName(name string) bool {
	parts := strings.Split(name, "-")
	if len(parts) != 3 || parts[0] != "range" || !sha256Hex.MatchString(parts[1]) {
		return false
	}
	size, err := strconv.ParseInt(parts[2], 10, 64)
	return err == nil && size > 0 && strconv.FormatInt(size, 10) == parts[2]
}

// The updater holds its normal per-root update lock while preparing. Keep
// only the current archive's range cache alongside the ordinary .part;
// aborting a stage leaves it alone, and successful installation/full-package
// fallback already cleans the download directory.
func (u *Updater) prepareRangeCache(r *release, groups []rangeGroup) (string, error) {
	if r.source != SourceGitHub || r.mirrorURL() != "" || !sha256Hex.MatchString(r.sha256) || r.size <= 0 {
		return "", nil
	}
	found := false
	for _, g := range groups {
		if resumableRangeGroup(g) {
			found = true
			break
		}
	}
	if !found {
		return "", nil
	}
	name := fmt.Sprintf("range-%s-%d", r.sha256, r.size)
	dir := u.l.downloadAt(name)
	if err := makeRangeCacheDir(u.l.download()); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(u.l.download())
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.Name() != name && rangeCacheName(entry.Name()) {
			// As with the whole-package cache, a stale file still held
			// by another program must not prevent the current update.
			_ = removeTree(u.l.downloadAt(entry.Name()))
		}
	}
	return dir, makeRangeCacheDir(dir)
}

func makeRangeCacheDir(path string) error {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || isReparsePoint(st) {
		return errs.New(errs.Internal, "区间下载缓存不是普通文件夹").WithOutput(path)
	}
	return nil
}

// A cached prefix is an incomplete ZIP range and is never installed on its
// own. The caller still extracts entries and checks the fresh manifest.
func openRangeCache(dir string, g rangeGroup) (*os.File, int64, error) {
	path := filepath.Join(dir, fmt.Sprintf("%d-%d.part", g.start, g.length))
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() || isReparsePoint(st) {
			return nil, 0, errs.New(errs.Internal, "区间下载缓存不是普通文件").WithOutput(path)
		}
	} else if !os.IsNotExist(err) {
		return nil, 0, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	offset := st.Size()
	if offset > g.length {
		offset = 0
	}
	return f, offset, nil
}
