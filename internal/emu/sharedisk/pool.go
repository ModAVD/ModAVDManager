package sharedisk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/host"
)

func poolLock(parent string) (*host.FileLock, error) {
	lock, ok, err := host.TryLock(filepath.Join(parent, poolName+".lock"))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.New(errs.Busy, "正在更新共享数据盘，请稍后重试")
	}
	return lock, nil
}

func (v Volume) ensurePool() (string, error) {
	dir := filepath.Join(v.parent(), poolName)
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	return dir, directory(dir)
}

// An exact hit is a single directory lookup. For diverged instances choose
// the base with the smallest conservative bound on changed clusters. Count
// non-zero -> zero too: a hole must not expose a former user's bytes.
func (v Volume) choose(ctx context.Context, x *index) (found object, hits int, err error) {
	dir, err := v.ensurePool()
	if err != nil {
		return found, 0, err
	}
	if _, e := os.Lstat(filepath.Join(dir, x.id)); e == nil {
		found, err = inspect(v.parent(), x.id)
		if err != nil {
			return found, 0, err
		}
		if found.Virtual != x.size || found.Blocks != x.count {
			return found, 0, errors.New("object metadata mismatch")
		}
		_, err = found.match(ctx, nil)
		return found, x.count, err
	} else if !os.IsNotExist(e) {
		return found, 0, e
	}
	dirs, err := os.ReadDir(dir)
	if err != nil {
		return found, 0, err
	}
	// Read small manifests first. Prefer a known content match before
	// scanning the bodies of any other, still unindexed snapshots.
	byHash := make(map[string]object)
	candidates := make([]object, 0, len(dirs))
	for _, entry := range dirs {
		if err = ctx.Err(); err != nil {
			return found, 0, err
		}
		if !validID(entry.Name()) {
			continue
		}
		obj, e := inspect(v.parent(), entry.Name())
		if e != nil {
			v.warn(e)
			continue
		}
		if obj.Virtual != x.size {
			continue
		}
		if sum := obj.checksum(); sum != "" {
			byHash[sum] = obj
		}
		candidates = append(candidates, obj)
	}
	if exact, ok := byHash[x.id]; ok {
		_, e := exact.match(ctx, nil)
		return exact, x.count, e
	}
	var table lookup
	best := x.count
	// A broken similarity candidate cannot invalidate a different disk.
	// Keep failures on an exact match fatal, and always honor cancellation.
	skip := func(id string, e error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) || errs.CodeOf(e) == errs.Canceled {
			return e
		}
		v.warn(fmt.Errorf("skipping shared object %s: %w", id, e))
		return nil
	}
	for _, candidate := range candidates {
		if err = ctx.Err(); err != nil {
			return found, 0, err
		}
		obj, e := v.ensureIndex(ctx, candidate)
		if e != nil {
			if err = skip(candidate.ID, e); err != nil {
				return found, 0, err
			}
			continue
		}
		if obj.checksum() == x.id {
			_, e = obj.match(ctx, nil)
			return obj, x.count, e
		}
		if obj.Blocks == 0 || obj.Blocks >= 2*x.count {
			continue
		}
		if table == nil {
			table = x.table()
		}
		n, e := obj.match(ctx, table)
		if e != nil {
			if err = skip(obj.ID, e); err != nil {
				return found, 0, err
			}
			continue
		}
		// A block changed from one non-zero value to another is charged
		// twice. QEMU performs the final bytewise difference and comparison.
		if cost := obj.Blocks + x.count - 2*n; cost < best {
			best, found, hits = cost, obj, n
		}
	}
	return found, hits, ctx.Err()
}

func (o object) match(ctx context.Context, t lookup) (int, error) {
	f, err := os.Open(o.path(objectIndex))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return t.match(ctx, f, o.checksum(), o.Virtual, o.indexSize())
}

// publishObject builds an independent, single-layer qcow2 image. The
// source's original backing and any other instance may subsequently go away.
func (v Volume) publishObject(ctx context.Context, x *index) (object, error) {
	var obj object
	if err := v.space(int64(x.count) * cluster); err != nil {
		return obj, err
	}
	dir := filepath.Join(v.parent(), poolName)
	tmp, err := os.MkdirTemp(dir, ".build-")
	if err != nil {
		return obj, err
	}
	defer discard(tmp)
	image := filepath.Join(tmp, objectImage)
	v.report("store", 0, 1)
	if err = v.convertStandalone(ctx, v.Overlay, image, x.size); err != nil {
		return obj, err
	}
	if err = flush(image); err != nil {
		return obj, err
	}
	if err = save(filepath.Join(tmp, objectIndex), func(w io.Writer) error { return x.write(ctx, w) }); err != nil {
		return obj, err
	}
	if err = sealFile(image); err != nil {
		return obj, err
	}
	st, err := regular(image)
	if err != nil {
		return obj, err
	}
	obj = object{ID: x.id, Virtual: x.size, Length: st.Size(), Modified: st.ModTime().UnixNano(), Blocks: x.count, dir: filepath.Join(dir, x.id)}
	if err = save(filepath.Join(tmp, objectMeta), func(w io.Writer) error { return json.NewEncoder(w).Encode(obj) }); err != nil {
		return obj, err
	}
	if err = syncDir(tmp); err != nil {
		return obj, err
	}
	if err = ctx.Err(); err != nil {
		return obj, err
	}
	if _, err = os.Lstat(obj.dir); !os.IsNotExist(err) {
		return obj, errors.New("object already exists")
	}
	if err = publish(tmp, obj.dir); err != nil {
		return obj, err
	}
	return obj, nil
}

// discard is limited to a private staging directory or an object moved out
// of the namespace under the pool lock. Never recursively remove a path
// read from metadata.
func discard(dir string) {
	for _, name := range []string{objectImage, objectIndex, objectMeta, "userdata.img", "userdata-qemu.img"} {
		p := filepath.Join(dir, name)
		if st, err := regular(p); err == nil {
			if st.Mode().Perm()&0200 == 0 {
				_ = os.Chmod(p, 0600)
			}
			_ = os.Remove(p)
		}
	}
	_ = os.Remove(dir)
}

// A qcow2 layer still resolves ../.modavd-shared after a sibling directory
// is renamed. Check the known layer and record names in every sibling,
// retaining the strict directory check for redirected or broken .avd entries.
func references(parent string) (map[string]int, error) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil, err
	}
	refs := make(map[string]int)
	for _, e := range entries {
		if e.Name() == poolName || !e.IsDir() && !strings.EqualFold(filepath.Ext(e.Name()), ".avd") {
			continue
		}
		dir := filepath.Join(parent, e.Name())
		if err = directory(dir); err != nil {
			return nil, err
		}
		if _, err := os.Lstat(filepath.Join(dir, swapName)); !os.IsNotExist(err) {
			return nil, fmt.Errorf("pending disk swap in %s", dir)
		}
		id, err := marker(dir)
		if err != nil {
			return nil, err
		}
		if id != "" {
			refs[id]++
		}
		for _, file := range []string{"userdata-qemu.img.qcow2", "userdata.img.qcow2"} {
			path := filepath.Join(dir, file)
			if _, err = regular(path); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return nil, err
			}
			h, err := readHeader(path, false)
			if err != nil {
				return nil, err
			}
			if live := ObjectID(h.base); live != "" {
				if live != id {
					refs[live]++
				}
			} else if base := strings.ToLower(h.base); strings.Contains(base, poolName) ||
				tempName(filepath.Base(base), ".modavd-share-", ".tmp") {
				return nil, fmt.Errorf("invalid pool reference in %s", path)
			}
		}
	}
	return refs, nil
}

// Only consider the specific object whose reference was just dropped.
// A failed cleanup leaves an extra copy rather than an invalid reference.
func collect(parent, id string) error {
	if !validID(id) {
		return errors.New("invalid object ID")
	}
	refs, err := references(parent)
	if err != nil || refs[id] > 0 {
		return err
	}
	return sweepObject(parent, id, false)
}

func sweepObject(parent, id string, live bool) error {
	obj, err := inspect(parent, id)
	if err != nil {
		return err
	}
	if err = cleanIndexes(obj); err != nil || live {
		return err
	}
	trash, err := os.MkdirTemp(filepath.Dir(obj.dir), ".drop-")
	if err != nil {
		return err
	}
	defer os.Remove(trash)
	old := filepath.Join(trash, id)
	if err = publish(obj.dir, old); err != nil {
		return err
	}
	discard(old)
	if _, err = os.Lstat(old); !os.IsNotExist(err) {
		return fmt.Errorf("object retained in %s", old)
	}
	return nil
}

// GuardRemoval serializes removing the last reference with all writers.
// Acquire the lock before removing anything. If a merge already holds it,
// busy is retryable and the instance still owns its reference. The caller
// holds the instance lifecycle locks and must defer the returned function
// when non-nil, including on an aborted or partially completed deletion.
func GuardRemoval(parent, dir string) (finish func() error, err error) {
	if filepath.Dir(dir) != parent || !strings.EqualFold(filepath.Ext(dir), ".avd") {
		return nil, nil
	}
	// A retry may already have lost both its marker and its layer.
	if _, e := os.Lstat(filepath.Join(parent, poolName)); os.IsNotExist(e) {
		if _, e = os.Lstat(filepath.Join(dir, swapName)); os.IsNotExist(e) {
			return nil, nil
		}
	}
	lock, err := poolLock(parent)
	if err != nil {
		return nil, err
	}
	if err = recoverLocked(dir); err != nil {
		lock.Unlock()
		return nil, recoveryError(err)
	}
	return func() error {
		defer lock.Unlock()
		return sweep(parent)
	}, nil
}
