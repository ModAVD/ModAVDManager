//go:build darwin || linux

package baseline

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
	"modavd/internal/posix"
)

type candidate struct {
	id         string
	tree, lock os.FileInfo
	stale      bool
}

// Collect removes obsolete initialization layouts first and limits the
// remaining entries by last use. A busy, unknown or changed entry survives.
// The caller can repeat collection after a lease closes. Never follow a
// directory link or recursively delete an unrecognized cache tree.
func (c *Cache) Collect(ctx context.Context, initVersion, keep int) ([]string, error) {
	if initVersion < 1 || keep < 0 {
		return nil, syscall.EINVAL
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return nil, err
	}
	var list []candidate
	var problems error
	// One lock can protect several interrupted builds and an installed
	// baseline. Resolve every staging name before considering any lock.
	keepLock := make(map[string]bool)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(problems, err)
		}
		name := entry.Name()
		match := orphanName.FindStringSubmatch(name)
		if match == nil {
			continue
		}
		key := match[1]
		if !entry.IsDir() {
			keepLock[key] = true
			continue
		}
		if err := c.cleanOrphan(ctx, key, name); err != nil {
			keepLock[key] = true
			problems = errors.Join(problems, err)
			continue
		}
		// A busy lease or unrecognized contents also leave the name in place.
		if _, err := os.Lstat(filepath.Join(c.dir, name)); !errors.Is(err, os.ErrNotExist) {
			keepLock[key] = true
			problems = errors.Join(problems, err)
		}
	}
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return nil, errors.Join(problems, err)
		}
		id := entry.Name()
		if key, ok := strings.CutSuffix(id, ".lock"); ok && !keepLock[key] && sha.MatchString(key) && entry.Type().IsRegular() {
			if _, err := os.Lstat(filepath.Join(c.dir, key)); errors.Is(err, os.ErrNotExist) {
				problems = errors.Join(problems, c.cleanOrphan(ctx, key, ""))
			}
			continue
		}
		if !entry.IsDir() || !sha.MatchString(id) {
			continue
		}
		dir := filepath.Join(c.dir, id)
		tree, err := entry.Info()
		if err != nil {
			continue
		}
		lock, err := os.Lstat(dir + ".lock")
		if err != nil || !posix.OwnedFile(lock) {
			continue
		}
		r, err := readReceipt(dir)
		if err != nil || r.Key.Init > initVersion {
			continue
		}
		list = append(list, candidate{id, tree, lock, r.Key.Init < initVersion})
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.stale != b.stale {
			return a.stale
		}
		if a.lock.ModTime().Equal(b.lock.ModTime()) {
			return a.id < b.id
		}
		return a.lock.ModTime().Before(b.lock.ModTime())
	})
	var removed []string
	for i, item := range list {
		if !item.stale && len(list)-i <= keep {
			break
		}
		if err = ctx.Err(); err != nil {
			return removed, errors.Join(problems, err)
		}
		ok, e := c.evict(ctx, item, keepLock[item.id])
		if e != nil {
			problems = errors.Join(problems, e)
		}
		if ok {
			removed = append(removed, item.id)
		}
	}
	return removed, errors.Join(problems, ctx.Err())
}

func (c *Cache) evict(ctx context.Context, item candidate, keepLock bool) (bool, error) {
	lock, err := c.lock(ctx, item.id, syscall.LOCK_EX, false)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer lock.Close()
	l, err := lock.Stat()
	if err != nil {
		return false, err
	}
	dir := filepath.Join(c.dir, item.id)
	current, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !os.SameFile(current, item.tree) || !os.SameFile(l, item.lock) || !l.ModTime().Equal(item.lock.ModTime()) {
		return false, nil
	}
	if _, err = readReceipt(dir); err != nil {
		return false, nil
	}
	disk, err := os.Lstat(filepath.Join(dir, diskName))
	if err != nil || !posix.OwnedFile(disk) || disk.Mode().Perm() != 0400 {
		return false, nil
	}
	trash := filepath.Join(c.dir, ".evict-"+item.id+"-"+rand.Text())
	if err = moveForEviction(dir, trash); err != nil {
		return false, err
	}
	for _, name := range []string{diskName, receiptName, ""} {
		if err = os.Remove(filepath.Join(trash, name)); err != nil {
			return false, err
		}
	}
	if !keepLock {
		if err = removeIdleLock(lock); err != nil {
			return true, err
		}
	}
	return true, syncDir(c.dir)
}

// The caller holds the exclusive lease. macOS can reject a rename of
// a 0500 directory. Restore the original inode if it stays in the cache.
func moveForEviction(dir, trash string) error {
	tree, err := openDir(dir)
	if err != nil {
		return err
	}
	defer tree.Close()
	if err := tree.Chmod(0700); err != nil {
		return err
	}
	if err := renameNoReplace(dir, trash); err != nil {
		return errors.Join(err, tree.Chmod(0500), tree.Sync())
	}
	return nil
}

var orphanName = regexp.MustCompile(`^\.(?:building|evict)-([0-9a-f]{64})-(?:[0-9]{1,10}|[A-Z2-7]{26})$`)

// Only a writer holding this inode may withdraw an empty, idle lock.
// Waiters validate the directory entry after acquiring their descriptor.
func removeIdleLock(f *os.File) error {
	info, err := checkFile(f, 0600)
	if err != nil {
		return err
	}
	current, err := os.Lstat(f.Name())
	if err != nil {
		return err
	}
	if info.Size() != 0 || !os.SameFile(info, current) {
		return ErrChanged
	}
	return os.Remove(f.Name())
}

// Only reclaim staging trees bearing a key, never untagged old directories,
// unknown files, links or a disposable donor that might still be running.
func (c *Cache) cleanOrphan(ctx context.Context, id, name string) error {
	// An unrecognized tree without a matching lock is outside this sweep.
	if _, err := os.Lstat(filepath.Join(c.dir, id+".lock")); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	lock, err := c.lock(ctx, id, syscall.LOCK_EX, false)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	if name != "" {
		path := filepath.Join(c.dir, name)
		dir, err := openDir(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer dir.Close()
		info, err := dir.Stat()
		if err != nil {
			return err
		}
		if info.Mode().Perm() != 0700 {
			return nil
		}
		files, err := dir.ReadDir(-1)
		if err != nil {
			return err
		}
		for _, f := range files {
			if f.Name() != diskName && f.Name() != receiptName {
				return nil
			}
			st, err := f.Info()
			if err != nil {
				return err
			}
			if !posix.OwnedFile(st) || (st.Mode().Perm() != 0400 && st.Mode().Perm() != 0600) {
				return nil
			}
		}
		for _, f := range files {
			if err := unix.Unlinkat(int(dir.Fd()), f.Name(), 0); err != nil {
				return err
			}
		}
		now, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !os.SameFile(info, now) {
			return ErrChanged
		}
		// Leave the lock until the separate sweep of the .lock entry.
		// Several interrupted operations may share the same key.
		return os.Remove(path)
	}
	_, err = os.Lstat(filepath.Join(c.dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return removeIdleLock(lock)
	}
	return err
}
