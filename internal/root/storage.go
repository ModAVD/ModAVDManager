package root

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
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

// StorageRecordIndex recognizes only published records, never a staging
// file or an alternate spelling such as .mas_01.storage.json.
func StorageRecordIndex(name string) (int, bool) {
	if !hasStorageIdentity || !strings.HasPrefix(name, ".") {
		return 0, false
	}
	name = strings.ToLower(name)
	digits := strings.TrimSuffix(strings.TrimPrefix(name, "."+AvdNamePrefix), ".storage.json")
	i, err := strconv.Atoi(digits)
	return i, err == nil && ValidIndex(i) && name == "."+AvdName(i)+".storage.json"
}

func (r *Root) DefaultInstanceDir(i int) string {
	return filepath.Join(r.AvdHome(), AvdName(i)+".avd")
}

func (r *Root) CheckLocalRemoval(i int, id string) error {
	if id == "" || r.LocalRemovalID(i) != id {
		return storageChanged(i)
	}
	return nil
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
	parent, err := r.storageParent(parent)
	if err != nil {
		return "", err
	}
	if err := checkStorageVolume(parent); err != nil {
		return "", err
	}
	return parent, nil
}

// Existing registrations remain resolvable even on a volume that no longer
// qualifies for new instances. In particular, the user can still copy out.
func (r *Root) storageParent(parent string) (string, error) {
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
	var entry storageForget
	if err != nil || json.Unmarshal(data, &entry) != nil || entry.Forgetting || !ValidIndex(i) || !filepath.IsAbs(entry.Root) || entry.Token == "" {
		return bad()
	}
	rec := entry.storageRecord
	moved := !strings.EqualFold(r.Dir, rec.Root)
	parent, err := r.storageParent(filepath.Dir(rec.Dir))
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
		if moved {
			return bad()
		}
		if _, err := os.Lstat(rec.Dir); errors.Is(err, fs.ErrNotExist) {
			if deleting == nil {
				return "", StorageRemovingError(i)
			}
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
		original := rec
		original.Removing = false
		expected, _ := json.Marshal(original)
		if !errors.Is(err, fs.ErrNotExist) && (err != nil || !bytes.Equal(owner, expected)) {
			return bad()
		}
		if deleting == nil {
			return "", StorageRemovingError(i)
		}
		return rec.Dir, nil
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

// A reader (or a restart after an interrupted write) must never see an
// empty record. Publish only the complete, flushed file without replacing
// another registration that could have appeared in the meantime.
func writeStorageRecord(path string, data []byte) error {
	temp := path + "." + rand.Text()
	if err := writeExclusive(temp, data); err != nil {
		return err
	}
	if err := publishStorageRecord(temp, path); err != nil {
		os.Remove(temp)
		return err
	}
	return nil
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
	if err := writeStorageRecord(marker, data); err != nil {
		return err
	}
	if err := writeStorageRecord(r.StorageRecord(i), data); err != nil {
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
	return r.removeStorage(i, dir, nil, false)
}

// RollbackStorage undoes an unpublished create or clone. Its caller owns
// metadata rollback, including any settings that predated the attempt.
func (r *Root) RollbackStorage(i int, dir string) error {
	return r.removeStorage(i, dir, nil, true)
}

// PrepareStorageResume binds a confirmation to an already finalizing slot.
// A replacement instance must not be deleted by a stale recovery dialog.
func (r *Root) PrepareStorageResume(i int) (func(int, string) error, error) {
	var expected storageRecord
	if _, err := r.resolveStorage(i, &expected); err != nil {
		return nil, err
	}
	if !expected.Removing {
		return nil, storageChanged(i)
	}
	return func(index int, dir string) error {
		return r.removeStorage(index, dir, &expected, false)
	}, nil
}

func StorageRemovingError(i int) error {
	return errs.WithDetail(errs.Newf(errs.NotReady, "实例 %d 删除未完成，请关闭占用实例文件夹的程序后继续删除", i), errs.Reason, "storage_removing")
}

func storageChanged(i int) error {
	return errs.Newf(errs.NotReady, "实例 %d 的登记已改变，请刷新列表后重试", i)
}

func (r *Root) removeStorage(i int, dir string, expected *storageRecord, rollback bool) error {
	var rec storageRecord
	current, err := r.resolveStorage(i, &rec)
	if err != nil {
		return err
	}
	if expected != nil && rec != *expected {
		return storageChanged(i)
	}
	if current != dir || rec.Dir != dir || dir == r.DefaultInstanceDir(i) {
		return fs.ErrInvalid
	}
	ini := filepath.Join(r.AvdHome(), AvdName(i)+".ini")
	reg, err := registrationID(ini)
	if err != nil {
		return err
	}
	verify := func() error {
		if id, err := registrationID(ini); err != nil || reg != id {
			return storageChanged(i)
		}
		var check storageRecord
		if _, err := r.resolveStorage(i, &check); err != nil {
			return err
		}
		if check != rec {
			return fs.ErrInvalid
		}
		return nil
	}
	remove := retryStorageRemoval(verify)
	if err := r.emptyStorage(i, &rec, remove); err != nil {
		return err
	}
	// Remove the registration before the record. Otherwise a locked INI
	// would look like an external instance with a missing record on retry.
	if err := verify(); err != nil {
		return err
	}
	if err := remove(func() error { return os.Remove(ini) }); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	reg = ""
	// The record remains visible and reserves the index until the old
	// settings are gone. A retry can finish with just this Removing record.
	if !rollback {
		if err := r.RemoveInstanceMeta(i); err != nil {
			return err
		}
	}
	// Saving metadata may have waited for another writer. Only unlink the
	// record that authorized this removal, even on the first attempt.
	if err := verify(); err != nil {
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
		if err := clearStorageContents(tree, remove); err != nil {
			return err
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
	// Removing now reserves the slot even if the next unlink fails.
	if err := remove(func() error { return clearDeletePending(tree) }); err != nil {
		return err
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

// Share RemoveTree's backoff across the entire delete. Retry only the
// failed operation, on the same registration and in the same phase.
func retryStorageRemoval(check func() error) func(func() error) error {
	wait := 20 * time.Millisecond
	return func(op func() error) error {
		for {
			err := op()
			// A metadata write already applied its own retry policy.
			var reported *errs.Error
			if err == nil || wait > 700*time.Millisecond || errors.As(err, &reported) || !retryableReplaceError(err) {
				return err
			}
			time.Sleep(wait)
			wait *= 2
			if err := check(); err != nil {
				return err
			}
		}
	}
}

// Snapshot every name and file ID before starting removal. A retry of
// RemoveAll on a busy subdirectory would enumerate and erase new files.
type storageEntry struct {
	name string
	info fs.FileInfo
}

func clearStorageContents(tree *os.Root, remove func(func() error) error) error {
	var files, dirs []storageEntry
	var config storageEntry
	err := fs.WalkDir(tree.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == "." {
			return err
		}
		name := filepath.FromSlash(path)
		if strings.EqualFold(name, deletePendingName) {
			if err := checkDeletePending(tree); err != nil {
				return err
			}
			return fs.SkipDir
		}
		if strings.EqualFold(name, StorageOwner) {
			if d.IsDir() {
				return fs.ErrInvalid
			}
			return nil
		}
		info, err := tree.Lstat(name)
		if err != nil {
			return err
		}
		entry := storageEntry{name, info}
		switch {
		case d.IsDir() != info.IsDir():
			return fs.ErrInvalid
		case info.IsDir() && !storageLink(info):
			dirs = append(dirs, entry)
		case strings.EqualFold(name, "config.ini"):
			config = entry
		default:
			files = append(files, entry)
		}
		if info.IsDir() && storageLink(info) {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(files)+len(dirs) != 0 || config.info != nil {
		if err := setDeletePending(tree); err != nil {
			return err
		}
	}
	for _, entry := range files {
		if err := remove(func() error { return entry.remove(tree) }); err != nil {
			return err
		}
	}
	// Children precede their parents. Remove refuses a nonempty folder.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := remove(func() error { return dirs[i].remove(tree) }); err != nil {
			return err
		}
	}
	// Verify on every attempt, including after config.ini itself was busy.
	check := func(allow string) error {
		left, err := fs.ReadDir(tree.FS(), ".")
		if err != nil {
			return err
		}
		for _, entry := range left {
			if name := entry.Name(); !strings.EqualFold(name, StorageOwner) && !strings.EqualFold(name, deletePendingName) && name != allow {
				return fs.ErrInvalid
			}
		}
		return nil
	}
	if config.info != nil {
		if err := remove(func() error {
			if err := check(config.name); err != nil {
				return err
			}
			return config.remove(tree)
		}); err != nil {
			return err
		}
	}
	return check("")
}

func (entry storageEntry) remove(tree *os.Root) error {
	info, err := tree.Lstat(entry.name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(entry.info, info) {
		return fs.ErrInvalid
	}
	return tree.Remove(entry.name)
}
