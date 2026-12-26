package root

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/errs"
)

// The launcher needs an absolute path in the INI, but that editable path
// alone must never direct manager operations (especially delete) elsewhere.
type storageRecord struct {
	Root     string `json:"root"`
	Dir      string `json:"dir"`
	Identity string `json:"identity"`
	Token    string `json:"token"`
	Removing bool   `json:"removing,omitempty"`
}

const StorageOwner = ".modavd-owner"
const ExternalStorageKey = "modavd.externalStorage"

func (r *Root) StorageRecord(i int) string {
	return filepath.Join(r.AvdHome(), "."+AvdName(i)+".storage.json")
}

func (r *Root) DefaultInstanceDir(i int) string {
	return filepath.Join(r.AvdHome(), AvdName(i)+".avd")
}

// Another bundle would treat an external mas_N.avd under its avd folder as
// local leftovers. An SDK alone is common outside ModAVD, so also require
// the instance directory when identifying a bundle by its layout alone.
func storageInsideBundle(dir string) bool {
	for _, name := range []string{MetadataFile, ManifestFile, "ModAVD.exe"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	avd, err := os.Lstat(filepath.Join(dir, AvdDir))
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	return err != nil || (avd.IsDir() || storageLink(avd)) && looksLikeRoot(dir)
}

// A storage parent is an existing, local folder outside any package. Only
// the newly created mas_N.avd child ever belongs to this manager.
func (r *Root) StorageParent(parent string) (string, error) {
	bad := func() (string, error) {
		return "", errs.New(errs.InvalidArgument, "实例存放目录须为整包外已存在的本地文件夹，不能使用链接或其他实例目录")
	}
	if !filepath.IsAbs(parent) || len(filepath.VolumeName(parent)) != 2 ||
		strings.ContainsAny(parent[2:], ":\r\n\x00") {
		return bad()
	}
	parent = filepath.Clean(parent)
	if !fixedVolume(parent) {
		return bad()
	}
	home, err := os.Stat(r.Dir)
	if err != nil {
		return "", err
	}
	for p := parent; ; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil || !st.IsDir() || storageLink(st) || os.SameFile(home, st) ||
			strings.HasSuffix(strings.ToLower(p), ".avd") || strings.HasSuffix(p, ".") || strings.HasSuffix(p, " ") || storageInsideBundle(p) {
			return bad()
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return parent, nil
}

func storageFile(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || storageLink(st) || st.Size() > 32768 {
		return nil, fs.ErrInvalid
	}
	return ReadFileShared(path)
}

func (r *Root) ResolveInstanceDir(i int) (string, error) {
	return r.resolveStorage(i, nil)
}

// ResolveDeleteDir is only for retrying an interrupted delete. A finalizing
// directory is never usable for opening, launching or copying an instance.
func (r *Root) ResolveDeleteDir(i int) (string, error) {
	return r.resolveStorage(i, &storageRecord{})
}

func (r *Root) resolveStorage(i int, deleting *storageRecord) (string, error) {
	normal := r.DefaultInstanceDir(i)
	if !hasStorageIdentity {
		return normal, nil
	}
	bad := func() (string, error) {
		return "", errs.Newf(errs.NotReady, "实例 %d 的存放目录不可用或归属不符，请检查磁盘和原目录", i)
	}
	data, err := storageFile(r.StorageRecord(i))
	if errors.Is(err, fs.ErrNotExist) {
		// A lost record must not turn an external slot into a local one.
		ini, _ := storageFile(filepath.Join(r.AvdHome(), AvdName(i)+".ini"))
		for _, line := range bytes.Split(ini, []byte{'\n'}) {
			if bytes.HasPrefix(bytes.TrimSpace(line), []byte(ExternalStorageKey+"=")) {
				return bad()
			}
		}
		return normal, nil
	}
	var rec storageRecord
	if err != nil || json.Unmarshal(data, &rec) != nil || !ValidIndex(i) || !filepath.IsAbs(rec.Root) || rec.Token == "" {
		return bad()
	}
	moved := !strings.EqualFold(r.Dir, rec.Root)
	parent, err := r.StorageParent(filepath.Dir(rec.Dir))
	if err != nil || filepath.Join(parent, AvdName(i)+".avd") != rec.Dir {
		return bad()
	}
	if _, err := os.Lstat(normal); !errors.Is(err, fs.ErrNotExist) {
		return bad()
	}
	if deleting != nil {
		*deleting = rec
	}
	if rec.Removing {
		if deleting == nil || moved {
			return bad()
		}
		if _, err := os.Lstat(rec.Dir); errors.Is(err, fs.ErrNotExist) {
			// The directory is already gone. Only the local registration remains.
			return rec.Dir, nil
		}
	}
	id, err := storageIdentity(rec.Dir)
	if err != nil || id != rec.Identity {
		return bad()
	}
	owner, err := storageFile(filepath.Join(rec.Dir, StorageOwner))
	if rec.Removing {
		// After the marker is removed a retry may remove the original empty
		// directory, but must never recurse into any new entries.
		if errors.Is(err, fs.ErrNotExist) {
			return rec.Dir, nil
		}
		rec.Removing = false
		data, _ = json.Marshal(rec)
	}
	if err != nil || !bytes.Equal(owner, data) {
		return bad()
	}
	// Report a changed bundle path only after confirming both records and
	// the volume and file ID. A different path never rebinds the instance.
	if moved {
		return "", errs.WithDetail(errs.Newf(errs.NotReady, "实例 %d 的整包路径已改变，请从原路径打开 ModAVD", i), errs.Reason, "storage_root_moved")
	}
	return rec.Dir, nil
}

// Callers constructing paths cannot all return errors. Use a deliberately
// invalid Windows filename so they cannot touch an unrelated directory.
func (r *Root) InstanceDir(i int) string {
	dir, err := r.ResolveInstanceDir(i)
	if err != nil {
		return filepath.Join(r.AvdHome(), AvdName(i)+".unavailable?")
	}
	return dir
}

func writeExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// RegisterStorage is called for a fresh directory under the config lock.
// The same record in both locations binds a slot to one directory, including
// its volume and file ID. A copied marker cannot claim another directory.
func (r *Root) RegisterStorage(i int, dir string) error {
	parent, err := r.StorageParent(filepath.Dir(dir))
	if err != nil {
		return err
	}
	if !ValidIndex(i) || filepath.Join(parent, AvdName(i)+".avd") != dir {
		return fs.ErrInvalid
	}
	id, err := storageIdentity(dir)
	if err != nil {
		return err
	}
	data, err := json.Marshal(storageRecord{Root: r.Dir, Dir: dir, Identity: id, Token: rand.Text()})
	if err != nil {
		return err
	}
	marker := filepath.Join(dir, StorageOwner)
	if err := writeExclusive(marker, data); err != nil {
		return err
	}
	if err := writeExclusive(r.StorageRecord(i), data); err != nil {
		os.Remove(marker)
		return err
	}
	return nil
}

// RemoveStorage deletes entries relative to a verified open directory.
// Commit a finalizing record before dropping the ownership marker. A failed
// final Remove (e.g. a process has the directory open) can then be retried
// even after a restart without allowing an arbitrary unmarked directory.
func (r *Root) RemoveStorage(i int, dir string) error {
	var rec storageRecord
	current, err := r.resolveStorage(i, &rec)
	if err != nil {
		return err
	}
	if current != dir || rec.Dir != dir || dir == r.DefaultInstanceDir(i) {
		return fs.ErrInvalid
	}
	// Share RemoveTree's backoff across the entire delete. Retry only the
	// failed operation, on the same registration and in the same phase.
	wait := 20 * time.Millisecond
	remove := func(op func() error) error {
		for {
			err := op()
			if err == nil || wait > 700*time.Millisecond || !retryableReplaceError(err) {
				return err
			}
			time.Sleep(wait)
			wait *= 2
			var check storageRecord
			if _, err := r.resolveStorage(i, &check); err != nil {
				return err
			}
			if check != rec {
				return fs.ErrInvalid
			}
		}
	}
	if err := r.emptyStorage(i, &rec, remove); err != nil {
		return err
	}
	// Remove the registration before the record. Otherwise a locked INI
	// would look like an external instance with a missing record on retry.
	ini := filepath.Join(r.AvdHome(), AvdName(i)+".ini")
	if err := remove(func() error { return os.Remove(ini) }); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return remove(func() error { return os.Remove(r.StorageRecord(i)) })
}

func (r *Root) emptyStorage(i int, rec *storageRecord, remove func(func() error) error) error {
	tree, err := os.OpenRoot(rec.Dir)
	if rec.Removing && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer tree.Close()
	pinned, err := tree.Stat(".")
	if err != nil {
		return err
	}
	st, err := os.Lstat(rec.Dir)
	if err != nil || !os.SameFile(pinned, st) {
		return fs.ErrInvalid
	}
	var check storageRecord
	if _, err := r.resolveStorage(i, &check); err != nil || check != *rec {
		return fs.ErrInvalid
	}
	if !rec.Removing {
		entries, err := fs.ReadDir(tree.FS(), ".")
		if err != nil {
			return err
		}
		// Keep config.ini visible if another entry stays busy. A retry
		// must not pick up new entries by enumerating the directory again.
		for _, config := range []bool{false, true} {
			for _, entry := range entries {
				name := entry.Name()
				if name == StorageOwner || strings.EqualFold(name, "config.ini") != config {
					continue
				}
				if err := remove(storageEntryRemoval(tree, name)); err != nil {
					return err
				}
			}
		}
		rec.Removing = true
		data, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		path := r.StorageRecord(i)
		temp := path + "." + rand.Text()
		if err := writeExclusive(temp, data); err != nil {
			return err
		}
		if err := ReplaceWithRetry(temp, path); err != nil {
			os.Remove(temp)
			return err
		}
	}
	if err := remove(func() error { return tree.Remove(StorageOwner) }); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := tree.Close(); err != nil {
		return err
	}
	id, err := storageIdentity(rec.Dir)
	if err != nil || id != rec.Identity {
		return fs.ErrInvalid
	}
	return remove(func() error { return os.Remove(rec.Dir) })
}

// A busy file can be replaced while we wait. Only retry its original identity.
func storageEntryRemoval(tree *os.Root, name string) func() error {
	var original fs.FileInfo
	return func() error {
		info, err := tree.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if original != nil && !os.SameFile(original, info) {
			return fs.ErrInvalid
		}
		original = info
		return tree.RemoveAll(name)
	}
}
