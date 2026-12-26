package components

// Old components the 0.51 preview of the new engine left in a root: its
// Android 17 debug image (google_apis, before 0.52 switched to the Play image)
// and the play-store-next component transplanted into it. 0.52 uses neither,
// but only offers them for deletion: nothing is deleted until the user asks
// (the manager's 补全组件 dialog, modavd components prune-legacy --yes).
//
// An instance still booting on the debug image (avd.LegacyNext) is a reason
// not to list them at all: its files must stay.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/root"
)

// legacyTarget is one fixed leftover, its directory relative to <root>\sdk.
type legacyTarget struct {
	ID, Name, Dir string
}

// legacyTargets are the only two directories that are ever listed or deleted.
// Their paths are fixed: system-images/android-37.0/google_apis/x86_64 was the
// 0.51 preview image, playstore-next the store transplanted into it
// (root.NextPlayStoreDir before #449).
var legacyTargets = []legacyTarget{
	{ID: "system-image", Name: "Android 17 调试版系统镜像", Dir: filepath.Join("system-images", "android-37.0", "google_apis", "x86_64")},
	{ID: "play-store", Name: "商店组件 play-store-next", Dir: "playstore-next"},
}

// LegacyItem is one leftover that can be deleted, with the actual size of the
// files in it (links are neither followed nor counted).
type LegacyItem struct {
	ID    string      `json:"id"`   // system-image / play-store
	Name  string      `json:"name"` // what it is
	Path  string      `json:"path"` // relative to the root folder, e.g. sdk\...
	Bytes int64       `json:"bytes"`
	info  fs.FileInfo // directory identity for the recheck, never sent to the client
}

// LegacyStatus is what can be cleaned. Blocked: instances of this root still
// boot on the 0.51 debug image (Instances), so nothing is listed.
type LegacyStatus struct {
	Root      string       `json:"root"`
	Blocked   bool         `json:"blocked"`
	Instances []int        `json:"instances"` // the instances still on the 0.51 debug image
	Items     []LegacyItem `json:"items"`
	Bytes     int64        `json:"bytes"` // all Items together
}

// LegacyPruneResult records completed removals even when a later item fails.
// Failed is the item that stopped the cleanup, not necessarily intact.
type LegacyPruneResult struct {
	Root         string       `json:"root"`
	Removed      []LegacyItem `json:"removed"`
	RemovedBytes int64        `json:"removed_bytes"`
	Failed       *LegacyItem  `json:"failed,omitempty"`
}

// SizeText is the item's size for people (1.46 GB, 12.3 MB …).
func (it LegacyItem) SizeText() string { return formatSize(float64(it.Bytes)) }

// SizeText is all items' size for people.
func (st LegacyStatus) SizeText() string { return formatSize(float64(st.Bytes)) }

// SizeText is the deleted size for people.
func (res LegacyPruneResult) SizeText() string { return formatSize(float64(res.RemovedBytes)) }

// Legacy lists the 0.51 preview leftovers of r, or says which instances
// still rely on them. It never broadens an incomplete instance listing.
func Legacy(r *root.Root) (*LegacyStatus, error) {
	if r == nil {
		return nil, errs.New(errs.NotFound, "找不到 ModAVD 根目录")
	}
	if info, err := os.Lstat(r.Dir); err != nil || !plainLegacyDir(info) {
		return nil, errs.Newf(errs.NotReady, "旧组件路径存在链接、目录联接或已变化，不能清理：%s", r.Dir)
	}
	users, err := avd.LegacyImageUsers(r)
	if err != nil {
		return nil, err
	}
	res := &LegacyStatus{Root: r.Dir, Blocked: len(users) != 0, Instances: users, Items: []LegacyItem{}}
	if res.Blocked {
		return res, nil
	}
	for _, t := range legacyTargets {
		err := withLegacyTarget(r, t.Dir, func(parent *os.Root, name string, before fs.FileInfo) error {
			path := filepath.Join(root.SDKDir, t.Dir)
			dir, err := parent.OpenRoot(name)
			if err != nil {
				return errs.Wrap(errs.Internal, err, "无法读取旧组件文件夹").WithOutput(err.Error())
			}
			defer dir.Close()
			info, err := dir.Stat(".")
			if err != nil || !plainLegacyDir(info) || !os.SameFile(before, info) {
				return errs.Newf(errs.NotReady, "旧组件路径存在链接、目录联接或已变化，不能清理：%s", path)
			}
			n, err := legacyDirSize(dir)
			if err != nil {
				return errs.Wrap(errs.Internal, err, "无法计算旧组件占用的磁盘空间").WithOutput(err.Error())
			}
			res.Items = append(res.Items, LegacyItem{ID: t.ID, Name: t.Name, Path: path, Bytes: n, info: info})
			res.Bytes += n
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

// PruneLegacy is the CLI's explicit --yes for both fixed components. The
// manager must use PruneLegacyItems with the IDs from its confirmation.
func PruneLegacy(r *root.Root) (*LegacyPruneResult, error) {
	ids := make([]string, 0, len(legacyTargets))
	for _, t := range legacyTargets {
		ids = append(ids, t.ID)
	}
	return PruneLegacyItems(r, ids)
}

// PruneLegacyItems deletes only the intersection of the confirmed nonempty
// set and the current scan. Neither IDs nor paths come from the UI unchecked.
func PruneLegacyItems(r *root.Root, ids []string) (*LegacyPruneResult, error) {
	confirmed := make(map[string]string)
	for _, id := range ids {
		for _, t := range legacyTargets {
			if id == t.ID {
				confirmed[id] = t.Dir
			}
		}
	}
	if len(ids) == 0 || len(confirmed) != len(ids) {
		return nil, errs.New(errs.InvalidArgument, "请选择要清理的旧组件，编号不能重复或超出列表")
	}
	st, err := Legacy(r)
	if err != nil {
		return nil, err
	}
	if st.Blocked {
		return nil, legacyInUse(len(st.Instances))
	}
	return pruneLegacyScan(r, st.Items, confirmed)
}

func pruneLegacyScan(r *root.Root, items []LegacyItem, confirmed map[string]string) (*LegacyPruneResult, error) {
	res := &LegacyPruneResult{Root: r.Dir, Removed: []LegacyItem{}}
	for _, item := range items {
		rel, ok := confirmed[item.ID]
		if !ok {
			continue
		}
		// Sizing a large image can take time. Re-read references before each
		// removal, then re-open every directory and compare the target itself.
		users, err := avd.LegacyImageUsers(r)
		if err != nil {
			return res.failedAt(item, err)
		}
		if len(users) != 0 {
			return res.failedAt(item, legacyInUse(len(users)))
		}
		removed, err := removeLegacyItem(r, rel, item)
		if err != nil {
			return res.failedAt(item, err)
		}
		if removed {
			res.Removed = append(res.Removed, item)
			res.RemovedBytes += item.Bytes
		}
	}
	return res, nil
}

// HTTP and CLI JSON return the error envelope instead of a result on failure.
// Keep the original error code, message and advice and expose only fixed IDs.
func (res *LegacyPruneResult) failedAt(item LegacyItem, err error) (*LegacyPruneResult, error) {
	res.Failed = &item
	ids := make([]string, len(res.Removed))
	for i, removed := range res.Removed {
		ids[i] = removed.ID
	}
	return res, errs.WithDetails(err, map[string]string{
		errs.RemovedComponents: strings.Join(ids, ","),
		errs.FailedComponent:   item.ID,
	})
}

func removeLegacyItem(r *root.Root, rel string, item LegacyItem) (bool, error) {
	removed := false
	err := withLegacyTarget(r, rel, func(parent *os.Root, name string, current fs.FileInfo) error {
		if item.info == nil || !os.SameFile(current, item.info) {
			return errs.Newf(errs.NotReady, "旧组件路径存在链接、目录联接或已变化，不能清理：%s", item.Path)
		}
		if err := parent.RemoveAll(name); err != nil {
			return errs.Wrap(errs.Internal, err, "无法删除旧组件文件夹").WithOutput(err.Error())
		}
		removed = true
		return nil
	})
	return removed, err
}

func legacyInUse(n int) error {
	return errs.Newf(errs.NotReady, "还有 %d 台实例在用 0.51 预览版的 Android 17 镜像，不能清理旧组件", n).
		WithAdvice("请先备份未同步的实例数据，再按 0.52.0 迁移说明确认删除旧实例并重新创建。清理旧组件不会删除实例数据盘。")
}

// withLegacyTarget walks from the confirmed root one directory handle at a
// time. An absent component is a no-op. A redirect or an uncertain identity
// anywhere (including sdk itself) aborts the operation. The callback can only
// remove a single fixed name relative to the parent it just checked.
func withLegacyTarget(r *root.Root, rel string, visit func(*os.Root, string, fs.FileInfo) error) error {
	if !filepath.IsLocal(rel) || rel == "." || rel != filepath.Clean(rel) {
		return errs.Newf(errs.Internal, "旧组件目录不在 sdk 下：%s", rel)
	}
	unsafe := func() error {
		return errs.Newf(errs.NotReady, "旧组件路径存在链接、目录联接或已变化，不能清理：%s", rel)
	}
	failed := func(err error) error {
		return errs.Wrap(errs.Internal, err, "无法读取旧组件文件夹").WithOutput(err.Error())
	}
	before, err := os.Lstat(r.Dir)
	if err != nil {
		return failed(err)
	}
	if !plainLegacyDir(before) {
		return unsafe()
	}
	parent, err := os.OpenRoot(r.Dir)
	if err != nil {
		return failed(err)
	}
	defer parent.Close()
	parts := strings.Split(filepath.Join(root.SDKDir, rel), string(filepath.Separator))
	for i, part := range parts {
		if now, err := parent.Stat("."); err != nil || !plainLegacyDir(now) || !os.SameFile(before, now) {
			return unsafe()
		}
		before, err = parent.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return failed(err)
		}
		if !plainLegacyDir(before) {
			return unsafe()
		}
		if i == len(parts)-1 {
			return visit(parent, part, before)
		}
		parent, err = parent.OpenRoot(part)
		if err != nil {
			return failed(err)
		}
		defer parent.Close()
	}
	return unsafe()
}

func plainLegacyDir(st fs.FileInfo) bool {
	return st.IsDir() && st.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0 && !legacyReparse(st)
}

// Walk only the opened directory's tree. Count regular files, never links.
func legacyDirSize(dir *os.Root) (int64, error) {
	var n int64
	err := fs.WalkDir(dir.FS(), ".", func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if legacyReparse(info) {
			if info.IsDir() {
				return fs.SkipDir
			}
		} else if info.Mode().IsRegular() {
			n += info.Size()
		}
		return nil
	})
	return n, err
}
