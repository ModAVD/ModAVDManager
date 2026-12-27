package root

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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

var (
	storageIDFormat    = regexp.MustCompile(`^[0-9a-f]{8}:[0-9a-f]{16}$`)
	storageTokenFormat = regexp.MustCompile(`^[A-Z2-7]{26,}$`)
)

// An interrupted copy can leave just the record. A finalizing delete
// always reports NotReady, even when the empty directory can be removed
// on retry. In both cases require an intact local record and actual absence,
// validating the nearest remaining parent with the usual storage checks.
func (r *Root) interruptedStorageMissing(rec storageForget, data []byte) bool {
	expected, err := json.Marshal(rec.storageRecord)
	if err != nil || !bytes.Equal(expected, data) || !strings.EqualFold(rec.Root, r.Dir) ||
		!storageIDFormat.MatchString(rec.Identity) || !storageTokenFormat.MatchString(rec.Token) {
		return false
	}
	p := filepath.VolumeName(rec.Dir) + string(filepath.Separator)
	parts := strings.Split(rec.Dir[len(p):], string(filepath.Separator))
	for _, part := range parts[:len(parts)-1] {
		if !filepath.IsLocal(part) || strings.HasSuffix(strings.ToLower(part), ".avd") ||
			strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	st, err := os.Lstat(p)
	if err != nil {
		return storageVolumeOffline(err)
	}
	// Walk down without following a redirected ancestor to probe its children.
	for _, part := range parts {
		if !st.IsDir() || storageLink(st) {
			return false
		}
		next := filepath.Join(p, part)
		st, err = os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			_, err := r.storageParent(p)
			return err == nil
		}
		if err != nil {
			return false
		}
		p = next
	}
	return false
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
	if err != nil || json.Unmarshal(data, &rec) != nil || rec.Removing && rec.Forgetting || rec.Token == "" || rec.Identity == "" ||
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
	} else if !errors.Is(err, fs.ErrNotExist) {
		return reject()
	}
	if !rec.Forgetting && (rec.Removing || ini == nil) && !r.interruptedStorageMissing(rec, data) {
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
	if !rec.matchesMeta(meta.Obj(), i, ini == nil) {
		return reject()
	}
	return rec, ini, nil
}

func (rec storageForget) matchesMeta(meta *jsonord.Obj, i int, noINI bool) bool {
	instances := meta.Get("instances")
	if instances.Kind() != jsonord.Object {
		return noINI && !meta.Has("instances")
	}
	index := strconv.Itoa(i)
	if !instances.Obj().Has(index) {
		return rec.Forgetting || noINI
	}
	// Only a delete can remove the INI before the instance metadata.
	if noINI && !rec.Removing && !rec.Forgetting {
		return false
	}
	k, ok := instances.Obj().Get(index).Obj().Get(InstanceEngineKey).Str()
	return ok && k == NextEngineName
}

// PrepareStorageForget binds a confirmed operation to this registration.
// The manager calls commit under the instance config lock after checking
// lifecycle locks and processes. A replacement registration fails the recheck.
func (r *Root) PrepareStorageForget(ctx context.Context, i int) (func(cleanup func() error) error, error) {
	expected, expectedINI, err := r.storageToForget(i)
	if err != nil {
		return nil, err
	}
	return func(cleanup func() error) error {
		rec, ini, err := r.storageToForget(i)
		if err != nil {
			return err
		}
		if rec != expected || !bytes.Equal(ini, expectedINI) {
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
			pending.Removing = false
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
			if !rec.matchesMeta(meta, i, ini == nil) {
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
