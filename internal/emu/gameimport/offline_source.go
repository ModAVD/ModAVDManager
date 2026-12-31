// SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"

	"modavd/internal/gamesource"
	"modavd/internal/gamesource/vendorfs"
)

type offlineSource struct {
	data, public, shared fs.FS
	apps                 map[string][]string
	apkSums              map[string][]string
}

func openOffline(ctx context.Context, s gamesource.Source) (importDevice, error) {
	dataPath, sdPath, releasePlayer, err := gamesource.OfflinePaths(ctx, s)
	if err != nil {
		return importDevice{}, err
	}
	data, c, err := vendorfs.Open(ctx, dataPath)
	if err != nil {
		releasePlayer()
		return importDevice{}, err
	}
	var sd io.Closer
	release := func() {
		if sd != nil {
			sd.Close()
		}
		c.Close()
		releasePlayer()
	}
	media, dir := data, "media/0/Android"
	if sdPath != "" {
		media, sd, err = vendorfs.Open(ctx, sdPath)
		dir = "0/Android"
	}
	var public fs.FS
	if err == nil {
		public, err = fs.Sub(media, dir)
	}
	if err == nil {
		var info fs.FileInfo
		info, err = fs.Stat(public, ".")
		if err == nil && !info.IsDir() {
			err = errSettings
		}
	}
	src := &offlineSource{data: data, public: public, apps: map[string][]string{}}
	if sdPath != "" {
		src.shared = media
	} else if err == nil {
		src.shared, err = fs.Sub(data, "media")
	}
	if err == nil {
		err = src.index()
	}
	if err != nil {
		release()
		return importDevice{}, err
	}
	return importDevice{offline: src, release: release}, nil
}

func (o *offlineSource) index() error {
	unavailable := map[string]bool{}
	err := readSettings(o.data, "system/users/0/package-restrictions.xml", "package-restrictions", "pkg", func(a attributes) error {
		if a["inst"] == "false" || a["inst"] == "0" || a["hidden"] == "true" || a["hidden"] == "1" {
			unavailable[a["name"]] = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	return readSettings(o.data, "system/packages.xml", "packages", "package", func(a attributes) error {
		pkg, code := a["name"], a["codePath"]
		if unavailable[pkg] || !validPackageName(pkg) {
			return nil
		}
		flags := a["publicFlags"]
		if flags == "" {
			flags = a["flags"]
		}
		if flags != "" {
			v, e := strconv.ParseInt(flags, 10, 64)
			if e != nil {
				return errSettings
			}
			if v&1 != 0 {
				return nil
			}
		}
		if !strings.HasPrefix(code, "/data/app/") || !resourcePath(code[1:]) {
			return errSettings
		}
		entries, e := fs.ReadDir(o.data, strings.TrimPrefix(code, "/data/"))
		if e != nil {
			return e
		}
		var files []string
		base := false
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".apk") {
				continue
			}
			if !entry.Type().IsRegular() || !resourcePath(name) {
				return errSettings
			}
			if name == "base.apk" {
				base = true
			}
			files = append(files, code+"/"+name)
		}
		if !base || len(files) > 256 || o.apps[pkg] != nil {
			return errSettings
		}
		o.apps[pkg] = files
		return nil
	})
}

// LDPlayer 9 mounts the SD card's shared obb directory at Android/obb.
// If both paths exist, only the running Android can tell which one it mounted.
func (o *offlineSource) storage(name string) (fs.FS, error) {
	if o.shared == nil || !strings.HasPrefix(name, "obb/") {
		return o.public, nil
	}
	pkg, _, _ := strings.Cut(strings.TrimPrefix(name, "obb/"), "/")
	dir := "obb/" + pkg
	_, err := fs.Stat(o.shared, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return o.public, nil
	}
	if err != nil {
		return nil, err
	}
	_, err = fs.Stat(o.public, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return o.shared, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.ErrUnsupported
}

func (o *offlineSource) list(dir string) ([]ResourceEntry, error) {
	disk, err := o.storage(dir)
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(disk, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []ResourceEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := []ResourceEntry{}
	for _, e := range entries {
		if (e.IsDir() || e.Type().IsRegular()) && resourcePath(e.Name()) {
			result = append(result, ResourceEntry{e.Name(), e.IsDir()})
		}
	}
	return result, nil
}

func (o *offlineSource) copyAPK(w io.Writer, file string) error {
	f, err := o.data.Open(strings.TrimPrefix(file, "/data/"))
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

func (o *offlineSource) hashes(files []string) ([]string, error) {
	key := strings.Join(files, "\x00")
	if cached, ok := o.apkSums[key]; ok {
		return cached, nil
	}
	var sums []string
	for _, file := range files {
		hash := sha256.New()
		if err := o.copyAPK(hash, file); err != nil {
			return nil, err
		}
		sums = append(sums, fmt.Sprintf("%x", hash.Sum(nil)))
	}
	slices.Sort(sums)
	if o.apkSums == nil {
		o.apkSums = make(map[string][]string)
	}
	o.apkSums[key] = sums
	return sums, nil
}

func (o *offlineSource) size(ctx context.Context, files []string) (int64, error) {
	var total int64
	for _, file := range files {
		var size int64
		if strings.HasPrefix(file, "/data/app/") {
			st, err := fs.Stat(o.data, strings.TrimPrefix(file, "/data/"))
			if err != nil {
				return 0, err
			}
			size = st.Size()
		} else {
			n, err := o.resources(ctx, file, nil, nil)
			if err != nil {
				return 0, err
			}
			size = n
		}
		if size < 0 || size > math.MaxInt64-total {
			return 0, fs.ErrInvalid
		}
		total += size
	}
	return total, nil
}

// Count and stream precisely the same entries. Never use host paths, extract
// files on the host or preserve special entries, ownership or extended metadata.
func (o *offlineSource) resources(ctx context.Context, full string, w io.Writer, p *importProgress) (int64, error) {
	root, ok := strings.CutPrefix(full, "/sdcard/Android/")
	if !ok || !resourcePath(root) {
		return 0, fs.ErrInvalid
	}
	prefix := strings.TrimSuffix(root, path.Base(root))
	var tw *tar.Writer
	var out *bufio.Writer
	var buf []byte
	if w != nil {
		// Batch small headers and payloads into the target's 32 KiB adb frames.
		out = bufio.NewWriterSize(w, 32<<10)
		buf = make([]byte, 128<<10)
		tw = tar.NewWriter(out)
	}
	var total int64
	disk, err := o.storage(root)
	if err != nil {
		return 0, err
	}
	err = fs.WalkDir(disk, root, func(file string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel := strings.TrimPrefix(file, prefix)
		if len(rel) > 4096 || !resourcePath(rel) || strings.Count(rel, "/") > 128 {
			return fs.ErrInvalid
		}
		h := tar.Header{Name: rel, Mode: 0770, Typeflag: tar.TypeDir}
		if !e.IsDir() {
			if !e.Type().IsRegular() {
				if file == root {
					return fs.ErrInvalid
				}
				if p != nil {
					p.skipped++
					if p.skipped == 1 {
						p.skippedExample = rel
					}
				}
				return nil
			}
			// Opening the file at preflight validates its extent tree before
			// the target is modified. Directory entries alone only expose the size.
			var st fs.FileInfo
			if tw == nil {
				st, err = fs.Stat(disk, file)
			} else {
				st, err = e.Info()
			}
			if err != nil {
				return err
			}
			if st.Size() < 0 || st.Size() > math.MaxInt64-total {
				return fs.ErrInvalid
			}
			h.Size, h.Typeflag, h.Mode = st.Size(), tar.TypeReg, 0660
			total += h.Size
		}
		if tw == nil {
			return nil
		}
		if err := tw.WriteHeader(&h); err != nil {
			return err
		}
		if e.IsDir() {
			return nil
		}
		f, err := disk.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		n, err := io.CopyBuffer(io.MultiWriter(tw, p), f, buf)
		if err == nil && n != h.Size {
			return io.ErrUnexpectedEOF
		}
		return err
	})
	if err == nil && tw != nil {
		if err = tw.Close(); err == nil {
			err = out.Flush()
		}
	}
	return total, err
}
