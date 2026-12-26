package root

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/jsonord"
)

// A pending forget is distinct from Removing: it authorizes only local
// bookkeeping. It must never authorize deleting an external directory.
// The changed record no longer matches the untouched external owner marker.
type storageForget struct {
	storageRecord
	Forgetting bool `json:"forgetting,omitempty"`
}

func forgetRejected(i int) error {
	return errs.Newf(errs.NotReady, "只能移除已登记且存放位置不可用的外部实例，未移除实例 %d", i)
}

// Verify only the local registration. The parent drive may be disconnected.
// Neither a stray INI nor a damaged sidecar suffices to release an index.
func (r *Root) storageToForget(i int) (storageForget, []byte, error) {
	var rec storageForget
	reject := func() (storageForget, []byte, error) { return rec, nil, forgetRejected(i) }
	if !hasStorageIdentity || !ValidIndex(i) {
		return reject()
	}
	// Cache and diagnostic cleanup must not follow a redirected local folder.
	for _, dir := range []string{r.AvdHome(), r.AppIconsDir(), r.LogsDir()} {
		st, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) && dir != r.AvdHome() {
			continue
		}
		if err != nil || !st.IsDir() || storageLink(st) {
			return reject()
		}
	}
	if _, err := os.Lstat(r.DefaultInstanceDir(i)); !errors.Is(err, fs.ErrNotExist) {
		return reject()
	}
	data, err := storageFile(r.StorageRecord(i))
	if err != nil || json.Unmarshal(data, &rec) != nil || rec.Removing || rec.Token == "" || rec.Identity == "" ||
		!filepath.IsAbs(rec.Root) || !filepath.IsAbs(rec.Dir) || len(filepath.VolumeName(rec.Dir)) != 2 ||
		filepath.Join(filepath.Dir(rec.Dir), AvdName(i)+".avd") != rec.Dir ||
		strings.ContainsAny(rec.Dir[2:], ":\r\n\x00") {
		return reject()
	}
	for _, home := range []string{r.Dir, rec.Root} {
		if rel, err := filepath.Rel(home, rec.Dir); err == nil && filepath.IsLocal(rel) {
			return reject()
		}
	}
	ini, err := storageFile(filepath.Join(r.AvdHome(), AvdName(i)+".ini"))
	if err == nil {
		_, fields := ReadKeyValues(ini, true)
		if fields[ExternalStorageKey] != "true" || !strings.EqualFold(fields["path"], rec.Dir) || fields["path.rel"] != "" {
			return reject()
		}
	} else if !rec.Forgetting || !errors.Is(err, fs.ErrNotExist) {
		return reject()
	}
	if _, err := r.ResolveInstanceDir(i); errs.CodeOf(err) != errs.NotReady {
		return reject()
	}
	st, err := os.Lstat(r.MetadataPath())
	if err != nil || !st.Mode().IsRegular() || storageLink(st) {
		return reject()
	}
	meta, err := r.ReadMetadata()
	if err != nil {
		return rec, nil, err
	}
	if !rec.matchesMeta(meta.Obj(), i) {
		return reject()
	}
	return rec, ini, nil
}

func (rec storageForget) matchesMeta(meta *jsonord.Obj, i int) bool {
	instances := meta.Get("instances")
	if instances.Kind() != jsonord.Object {
		return false
	}
	index := strconv.Itoa(i)
	if rec.Forgetting && !instances.Obj().Has(index) {
		return true
	}
	k, ok := instances.Obj().Get(index).Obj().Get(InstanceEngineKey).Str()
	return ok && k == NextEngineName
}

// PrepareStorageForget binds a confirmed operation to this registration.
// The manager calls commit under the instance config lock after checking
// lifecycle locks and processes. A replacement registration fails the recheck.
func (r *Root) PrepareStorageForget(ctx context.Context, i int) (func(cleanup func() error) error, error) {
	expected, _, err := r.storageToForget(i)
	if err != nil {
		return nil, err
	}
	return func(cleanup func() error) error {
		rec, ini, err := r.storageToForget(i)
		if err != nil {
			return err
		}
		if rec != expected {
			return forgetRejected(i)
		}
		if err := ctx.Err(); err != nil {
			return errs.Wrap(errs.Canceled, err, "已取消")
		}
		path := r.StorageRecord(i)
		// Keep the number occupied through the last unlink. If the manager
		// stops here, a retry can distinguish a missing INI or metadata entry
		// from a registration that was already damaged before this operation.
		if !rec.Forgetting {
			pending := rec
			pending.Forgetting = true
			data, err := json.Marshal(pending)
			if err != nil {
				return err
			}
			temp := path + "." + rand.Text()
			if err := writeExclusive(temp, data); err != nil {
				return err
			}
			if err := ReplaceWithRetry(temp, path); err != nil {
				os.Remove(temp)
				return err
			}
		}
		if err := r.editMetadataContext(ctx, func(meta *jsonord.Obj) (bool, error) {
			if !rec.matchesMeta(meta, i) {
				return false, forgetRejected(i)
			}
			instances := meta.Get("instances").Obj()
			key := strconv.Itoa(i)
			if !instances.Has(key) {
				return false, nil
			}
			instances.Delete(key)
			return true, nil
		}); err != nil {
			return err
		}
		// Only clear per-index state after the registration recheck and
		// metadata commit. A cleanup failure must still reserve this slot.
		if err := cleanup(); err != nil {
			return err
		}
		iniPath := filepath.Join(r.AvdHome(), AvdName(i)+".ini")
		if ini != nil {
			if err := os.Remove(iniPath); err != nil {
				return err
			}
		}
		if err := os.Remove(path); err != nil {
			// Keep the item visible for a retry from the manager.
			if ini != nil {
				return errors.Join(err, writeExclusive(iniPath, ini))
			}
			return err
		}
		return nil
	}, nil
}
