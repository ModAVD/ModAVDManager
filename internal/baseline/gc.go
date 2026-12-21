//go:build darwin && arm64 && cgo

package baseline

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"syscall"

	"modavd/internal/macos"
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
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		id := entry.Name()
		if !entry.IsDir() || !sha.MatchString(id) {
			continue
		}
		dir := filepath.Join(c.dir, id)
		tree, err := entry.Info()
		if err != nil {
			continue
		}
		lock, err := os.Lstat(dir + ".lock")
		if err != nil || !singleFile(lock) {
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
			return removed, err
		}
		ok, e := c.evict(ctx, item)
		if e != nil {
			return removed, e
		}
		if ok {
			removed = append(removed, item.id)
		}
	}
	return removed, nil
}

func (c *Cache) evict(ctx context.Context, item candidate) (bool, error) {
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
	if err != nil || !singleFile(disk) || disk.Mode().Perm() != 0400 {
		return false, nil
	}
	trash := filepath.Join(c.dir, ".evict-"+rand.Text())
	if err = moveForEviction(dir, trash); err != nil {
		return false, err
	}
	for _, name := range []string{diskName, receiptName, ""} {
		if err = os.Remove(filepath.Join(trash, name)); err != nil {
			return false, err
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
	if err := macos.RenameNoReplace(dir, trash); err != nil {
		return errors.Join(err, tree.Chmod(0500), tree.Sync())
	}
	return nil
}
