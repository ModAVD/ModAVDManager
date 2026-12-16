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
	ID    string `json:"id"`   // system-image / play-store
	Name  string `json:"name"` // what it is
	Path  string `json:"path"` // relative to the root folder, e.g. sdk\...
	Bytes int64  `json:"bytes"`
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

// LegacyPruneResult is what PruneLegacy deleted.
type LegacyPruneResult struct {
	Root         string       `json:"root"`
	Removed      []LegacyItem `json:"removed"`
	RemovedBytes int64        `json:"removed_bytes"`
}

// SizeText is the item's size for people (1.46 GB, 12.3 MB …).
func (it LegacyItem) SizeText() string { return formatSize(float64(it.Bytes)) }

// SizeText is all items' size for people.
func (st LegacyStatus) SizeText() string { return formatSize(float64(st.Bytes)) }

// SizeText is the deleted size for people.
func (res LegacyPruneResult) SizeText() string { return formatSize(float64(res.RemovedBytes)) }

// Legacy lists the 0.51 preview leftovers of r, or says that instances still
// use them. It only reads.
func Legacy(r *root.Root) (*LegacyStatus, error) {
	if r == nil {
		return nil, errs.New(errs.NotFound, "找不到 ModAVD 根目录")
	}
	res := &LegacyStatus{Root: r.Dir, Instances: []int{}, Items: []LegacyItem{}}
	list, err := avd.List(r)
	if err != nil {
		return nil, err
	}
	for _, in := range list {
		if in.LegacyNext() {
			res.Instances = append(res.Instances, in.Index)
		}
	}
	if len(res.Instances) > 0 {
		res.Blocked = true
		return res, nil
	}
	for _, t := range legacyTargets {
		p, err := legacyPath(r.SDK(), t.Dir)
		if err != nil {
			return nil, err
		}
		st, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "看不了旧组件目录："+p)
		}
		if !plainLegacyDir(st) {
			// A link or junction is never followed, counted or deleted.
			continue
		}
		n, err := legacyDirSize(p)
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "算不了旧组件目录的大小："+p)
		}
		rel, err := filepath.Rel(r.Dir, p)
		if err != nil {
			rel = p
		}
		res.Items = append(res.Items, LegacyItem{ID: t.ID, Name: t.Name, Path: rel, Bytes: n})
		res.Bytes += n
	}
	return res, nil
}

// PruneLegacy deletes exactly the two fixed leftovers under r's sdk, after
// checking again that no instance still uses the debug image. It never follows
// a link or junction, and deletes directly (as instances and the update's
// trash are deleted; there is no recycle bin elsewhere in this program).
func PruneLegacy(r *root.Root) (*LegacyPruneResult, error) {
	st, err := Legacy(r)
	if err != nil {
		return nil, err
	}
	if st.Blocked {
		return nil, errs.Newf(errs.NotReady, "还有 %d 台实例在用 0.51 预览版的 Android 17 镜像，不能清理旧组件", len(st.Instances)).
			WithAdvice("先用 modavd delete <编号> --yes 删掉这些实例，再清理旧组件")
	}
	res := &LegacyPruneResult{Root: r.Dir, Removed: []LegacyItem{}}
	for _, t := range legacyTargets {
		p, err := legacyPath(r.SDK(), t.Dir)
		if err != nil {
			return nil, err
		}
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "看不了旧组件目录："+p)
		}
		if !plainLegacyDir(fi) {
			continue
		}
		n, err := legacyDirSize(p)
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "算不了旧组件目录的大小："+p)
		}
		if err := os.RemoveAll(p); err != nil {
			return nil, errs.Wrap(errs.Internal, err, "删不掉旧组件目录："+p)
		}
		rel, err := filepath.Rel(r.Dir, p)
		if err != nil {
			rel = p
		}
		res.Removed = append(res.Removed, LegacyItem{ID: t.ID, Name: t.Name, Path: rel, Bytes: n})
		res.RemovedBytes += n
	}
	return res, nil
}

// legacyPath is rel under sdk, refused when the cleaned path is not inside sdk
// (a fixed relative path is used, but the check keeps a bug from deleting
// outside the root).
func legacyPath(sdk, rel string) (string, error) {
	p := filepath.Join(sdk, rel)
	inside, err := filepath.Rel(sdk, p)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) || filepath.IsAbs(inside) {
		return "", errs.Newf(errs.Internal, "旧组件目录不在 sdk 下：%s", p)
	}
	return p, nil
}

// plainLegacyDir is a real directory, not a link or junction (the rule of
// removePlainDir in the manager).
func plainLegacyDir(st fs.FileInfo) bool {
	return st.IsDir() && st.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0
}

// legacyDirSize sums the regular files under dir. WalkDir does not follow
// links; they are skipped here as well, so a junction cannot pull another
// tree's size in.
func legacyDirSize(dir string) (int64, error) {
	var n int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		n += info.Size()
		return nil
	})
	return n, err
}
