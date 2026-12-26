// Copyright 2026 jinghero

// Package usage measures allocated file space under one ModAVD root on demand.
package usage

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/report"
	"modavd/internal/root"
)

type Result struct {
	ExternalInstances bool        `json:"external_instances,omitempty"`
	TotalBytes        uint64      `json:"total_bytes"`
	FreeBytes         *uint64     `json:"free_bytes"`
	InstancesBytes    uint64      `json:"instances_bytes"`
	Instances         []*Instance `json:"instances"`
	ComponentsBytes   uint64      `json:"components_bytes"`
	CacheBytes        uint64      `json:"cache_bytes"`
	LogsBytes         uint64      `json:"logs_bytes"`
	OtherBytes        uint64      `json:"other_bytes"`
	Unreadable        int         `json:"unreadable"`
	SkippedLinks      int         `json:"skipped_links"`
}

type Instance struct {
	Index        int    `json:"index"`
	TotalBytes   uint64 `json:"total_bytes"`
	DataBytes    uint64 `json:"data_bytes"`
	OverlayBytes uint64 `json:"overlay_bytes"`
	OtherBytes   uint64 `json:"other_bytes"`
}

func Scan(ctx context.Context, r *root.Root) (*Result, error) {
	// The data disk files are the instance's engine's (engine.Spec.DataDisk):
	// the classic engine and the new one name them differently.
	return scan(ctx, r.Dir, allocation, available, func(i int) []string { return dataDiskNames(r, i) })
}

// dataDiskNames is instance i's data disk file names, by its engine. An engine
// this version does not know has none: its files are never counted as a data
// disk (they stay other bytes of the instance).
func dataDiskNames(r *root.Root, i int) []string {
	k, ok := engine.Of(r.InstanceMeta(i))
	if !ok {
		return nil
	}
	spec, _ := engine.For(k)
	return spec.DataDisk
}

// Keep file names and OS errors out of partial results. A failed allocation
// query must never turn a sparse file's logical length into occupied space.
// dataDisk is instance i's data disk file names (nil: none count as one).
func scan(ctx context.Context, dir string, size func(*os.File, string, fs.FileInfo) (uint64, fileID, error),
	free func(string) (uint64, error), dataDisk func(int) []string) (*Result, error) {
	const rootError = "无法读取存储用量，请检查根目录和访问权限"
	info, err := os.Lstat(dir)
	if err == nil && isLink(info) {
		return nil, errs.New(errs.Internal, "根目录是符号链接或目录联接，请从实际目录查看存储用量")
	}
	if err != nil || !info.IsDir() {
		return nil, errs.New(errs.Internal, rootError)
	}
	base, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, rootError)
	}
	defer base.Close()
	anchor, err := base.Open(".")
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, rootError)
	}
	defer anchor.Close()
	result := &Result{Instances: []*Instance{}}
	if n, err := free(dir); err == nil {
		result.FreeBytes = &n
	}
	seen := map[fileID]bool{}
	byIndex := map[int]*Instance{}
	diskNames := map[int]map[string]bool{}
	isDataDisk := func(i int, name string) bool {
		set := diskNames[i]
		if set == nil {
			set = map[string]bool{}
			for _, n := range dataDisk(i) {
				set[strings.ToLower(n)] = true
			}
			diskNames[i] = set
		}
		return set[name]
	}
	walk := func(base *os.Root, anchor *os.File, prefix string) error {
		return fs.WalkDir(base.FS(), ".", func(path string, d fs.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return errs.New(errs.Canceled, "已取消")
			}
			if walkErr != nil {
				if path == "." {
					return errs.Wrap(errs.Internal, walkErr, rootError)
				}
				result.Unreadable++
				return nil
			}
			// Windows already enumerated the file attributes. Root.Lstat
			// would request read access and miss exclusively opened disks.
			var info fs.FileInfo
			var err error
			if runtime.GOOS == "windows" && !d.IsDir() {
				info, err = d.Info()
			} else {
				info, err = base.Lstat(filepath.FromSlash(path))
			}
			if err != nil || isLink(info) {
				if err != nil {
					result.Unreadable++
				} else {
					result.SkippedLinks++
				}
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			n, id, err := size(anchor, filepath.FromSlash(path), info)
			if err != nil {
				result.Unreadable++
				return nil
			}
			if id != (fileID{}) {
				if seen[id] {
					return nil
				}
				seen[id] = true
			}
			result.TotalBytes += n
			result.add(byIndex, prefix+strings.ToLower(path), n, isDataDisk)
			return nil
		})
	}
	if err := walk(base, anchor, ""); err != nil {
		return nil, err
	}
	r := &root.Root{Dir: dir}
	for i := 0; i <= root.MaxIndex; i++ {
		if !root.ValidIndex(i) {
			continue
		}
		external, err := r.ResolveInstanceDir(i)
		if err != nil {
			result.Unreadable++
			continue
		}
		if external == r.DefaultInstanceDir(i) {
			continue
		}
		result.ExternalInstances = true
		tree, err := os.OpenRoot(external)
		if err != nil {
			result.Unreadable++
			continue
		}
		file, err := tree.Open(".")
		if err == nil {
			err = walk(tree, file, root.AvdDir+"/"+root.AvdName(i)+".avd/")
			file.Close()
		}
		tree.Close()
		if err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			result.Unreadable++
		}
	}
	slices.SortFunc(result.Instances, func(a, b *Instance) int { return a.Index - b.Index })
	return result, nil
}

var instancePath = regexp.MustCompile(`^mas_([0-9]+)(?:\.avd/(.+)|\.ini)$`)

func (r *Result) add(byIndex map[int]*Instance, path string, n uint64, isDataDisk func(int, string) bool) {
	top, rest, _ := strings.Cut(path, "/")
	switch top {
	case root.AvdDir:
		match := instancePath.FindStringSubmatch(rest)
		if match == nil {
			r.OtherBytes += n
			return
		}
		i, err := strconv.Atoi(match[1])
		if err != nil {
			r.OtherBytes += n
			return
		}
		inst := byIndex[i]
		if inst == nil {
			inst = &Instance{Index: i}
			byIndex[i] = inst
			r.Instances = append(r.Instances, inst)
		}
		r.InstancesBytes += n
		inst.TotalBytes += n
		switch {
		case isDataDisk(i, match[2]):
			inst.DataBytes += n
		case match[2] == "system.img.qcow2" || match[2] == "vendor.img.qcow2":
			inst.OverlayBytes += n
		default:
			inst.OtherBytes += n
		}
		return
	case root.SDKDir:
		if strings.HasPrefix(rest, ".staging/") {
			r.CacheBytes += n
		} else {
			r.ComponentsBytes += n
		}
		return
	case root.ComponentsDir, root.GuestPatchDir, "tools", "modavd.exe", "modavd.app", "modavd":
		r.ComponentsBytes += n
		return
	case root.ShaderCacheDir, root.AppIconsDir, "downloads", ".update":
		r.CacheBytes += n
		return
	case root.LogsDir:
		r.LogsBytes += n
		return
	}
	if path == top && report.IsReportZip(top) {
		r.LogsBytes += n
		return
	}
	r.OtherBytes += n
}
