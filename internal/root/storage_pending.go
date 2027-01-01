package root

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

// A directory can be created in one step even when config.ini or the
// metadata file is busy. It stays with the files through an interrupted
// deletion. Never recursively remove this marker or follow a reparse point.
const deletePendingName = ".modavd-delete.pending"

func setDeletePending(tree *os.Root) error {
	if err := tree.Mkdir(deletePendingName, 0700); err == nil || !errors.Is(err, fs.ErrExist) {
		return err
	}
	return checkDeletePending(tree)
}

func checkDeletePending(tree *os.Root) error {
	st, err := tree.Lstat(deletePendingName)
	if err != nil {
		return err
	}
	if !st.IsDir() || storageLink(st) {
		return fs.ErrInvalid
	}
	entries, err := fs.ReadDir(tree.FS(), deletePendingName)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fs.ErrInvalid
	}
	return nil
}

func clearDeletePending(tree *os.Root) error {
	if err := checkDeletePending(tree); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return tree.Remove(deletePendingName)
}

// Bind both the INI contents and its file identity. Unpublished creations
// and finalizing external slots may already have no INI.
func registrationID(path string) (string, error) {
	data, err := storageFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	id, err := storageEntryID(path, false)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s:%x", id, sha256.Sum256(data)), nil
}

// DeletePendingID binds a confirmation to the interrupted deletion, its
// registration and the remaining files. Only scan on Windows when the marker
// exists. A failed scan blocks normal use and cannot authorize deletion.
func (r *Root) DeletePendingID(i int, dir string) (string, error) {
	if !hasStorageIdentity {
		return "", nil
	}
	if _, err := os.Lstat(filepath.Join(dir, deletePendingName)); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	tree, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer tree.Close()
	if err := checkDeletePending(tree); err != nil {
		return "", err
	}
	reg, err := registrationID(filepath.Join(r.AvdHome(), AvdName(i)+".ini"))
	if err != nil {
		return "", err
	}
	meta, err := r.readMetadata()
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	fmt.Fprintf(hash, "%q %q %q\n", dir, reg, meta.Obj().Get("instances").Obj().Get(strconv.Itoa(i)).MarshalPython())
	err = fs.WalkDir(tree.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := tree.Lstat(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		if storageLink(st) {
			return fs.ErrInvalid
		}
		id, err := storageEntryID(filepath.Join(dir, filepath.FromSlash(name)), st.IsDir())
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%q %s %d %d\n", name, id, st.Size(), st.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

// CheckPendingRemoval runs under the lifecycle locks and again under the
// configuration lock before touching the files the user confirmed.
func (r *Root) CheckPendingRemoval(i int, dir, id string) error {
	if current, err := r.ResolveDeleteDir(i); err != nil || current != dir || id == "" {
		return storageChanged(i)
	}
	if current, err := r.DeletePendingID(i, dir); err != nil || current != id {
		return storageChanged(i)
	}
	return nil
}
